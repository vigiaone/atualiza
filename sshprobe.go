package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Target is a host the probe runs on. Targets file, one per line:
//
//	name   address[:port]   [user]
//	sierra sierra.example.org:44400 root
//
// The key's authorized_keys entry on the host forces the probe as the only
// command (command="/usr/local/sbin/atualiza-probe",restrict), so this
// program never chooses what runs there.
type Target struct {
	Name, Addr, User string
}

// Skip leaves containers of one guest (or of the host itself) out of every round:
// the job containers a CI runner starts for other people's pipelines. In the
// targets file, after or before the target it names:
//
//	skip <target>/<guest> [container-glob ...]
//	skip pve1/ci-runner                          every container on that guest
//	skip pve1/gitlab-runner runner-*-project-*   only the containers whose name matches
//	skip mail/- FORGEJO-ACTIONS-TASK-*           "-" is the host itself
//
// The globs are path.Match patterns on the container name. "skip" is therefore not
// a target name.
type Skip struct {
	Target string   `json:"target"`
	Guest  string   `json:"guest"`           // "-": the host itself
	Globs  []string `json:"globs,omitempty"` // none: every container
}

// Where is the Item.Where of the containers it covers: "target" or "target/guest".
func (s Skip) Where() string {
	if s.Guest == "-" {
		return s.Target
	}
	return s.Target + "/" + s.Guest
}

// covers: the container named ctr runs where this skip applies and matches it.
func (s Skip) covers(where, ctr string) bool {
	if where != s.Where() {
		return false
	}
	if len(s.Globs) == 0 {
		return true
	}
	for _, g := range s.Globs {
		if ok, _ := path.Match(g, ctr); ok {
			return true
		}
	}
	return false
}

func parseTargets(rd io.Reader) ([]Target, error) {
	ts, _, err := parseTargetsFile(rd)
	return ts, err
}

// parseTargetsFile reads the targets and the skip lines. A skip may name a target
// defined further down; one that names no target at all is an error.
func parseTargetsFile(rd io.Reader) ([]Target, []Skip, error) {
	var out []Target
	type pending struct {
		Skip
		line int
	}
	var skips []pending
	names := map[string]bool{}
	sc := bufio.NewScanner(rd)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "skip" {
			s, err := parseSkip(f[1:])
			if err != nil {
				return nil, nil, fmt.Errorf("targets line %d: %w", n, err)
			}
			skips = append(skips, pending{s, n})
			continue
		}
		if len(f) < 2 || len(f) > 3 {
			return nil, nil, fmt.Errorf("targets line %d: name address[:port] [user]", n)
		}
		t := Target{Name: f[0], Addr: f[1], User: "root"}
		if len(f) == 3 {
			t.User = f[2]
		}
		if _, _, err := net.SplitHostPort(t.Addr); err != nil {
			t.Addr = net.JoinHostPort(t.Addr, "22")
		}
		names[t.Name] = true
		out = append(out, t)
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	var list []Skip
	seen := map[string]int{}
	for _, s := range skips {
		if !names[s.Target] {
			return nil, nil, fmt.Errorf("targets line %d: skip names %q, which is not a target", s.line, s.Target)
		}
		if first, dup := seen[s.Where()]; dup {
			return nil, nil, fmt.Errorf("targets line %d: %s/%s already skipped on line %d (put the globs on one line)", s.line, s.Target, s.Guest, first)
		}
		seen[s.Where()] = s.line
		list = append(list, s.Skip)
	}
	return out, list, nil
}

// parseSkip: "<target>/<guest> [container-glob ...]", what follows the word skip.
func parseSkip(f []string) (Skip, error) {
	const form = "skip <target>/<guest> [container-glob ...] (guest - for the host itself)"
	if len(f) == 0 {
		return Skip{}, fmt.Errorf("%s", form)
	}
	target, guest, ok := strings.Cut(f[0], "/")
	if !ok || target == "" || guest == "" || strings.Contains(guest, "/") {
		return Skip{}, fmt.Errorf("%q: %s", f[0], form)
	}
	s := Skip{Target: target, Guest: guest}
	for _, g := range f[1:] {
		if _, err := path.Match(g, ""); err != nil {
			return Skip{}, fmt.Errorf("container glob %q: %w", g, err)
		}
		s.Globs = append(s.Globs, g)
	}
	return s, nil
}

// applySkips drops the probe's items that a skip covers, before anything else sees
// them (classification, the report, the state, the messages). skipped counts them
// by where they ran.
func applySkips(items []Item, skips []Skip) (kept []Item, skipped map[string]int) {
	skipped = map[string]int{}
	for _, it := range items {
		drop := false
		if it.Source == "ssh" {
			for _, s := range skips {
				if s.covers(it.Where, it.Container) {
					drop = true
					break
				}
			}
		}
		if drop {
			skipped[it.Where]++
			continue
		}
		kept = append(kept, it)
	}
	return kept, skipped
}

// skipSummary: "5 containers skipped (pve1/ci-runner 3, pve2/runner 2)", for the log.
func skipSummary(skipped map[string]int) string {
	wheres := make([]string, 0, len(skipped))
	total := 0
	for w, n := range skipped {
		wheres = append(wheres, w)
		total += n
	}
	sort.Strings(wheres)
	parts := make([]string, len(wheres))
	for i, w := range wheres {
		parts[i] = fmt.Sprintf("%s %d", w, skipped[w])
	}
	s := fmt.Sprintf("%d containers skipped", total)
	if len(parts) > 0 {
		s += " (" + strings.Join(parts, ", ") + ")"
	}
	return s
}

// SSHProbe runs the probe on every target, a few at a time.
type SSHProbe struct {
	Targets  []Target
	Config   *ssh.ClientConfig
	Timeout  time.Duration // per host, connect + probe
	Parallel int
}

func newSSHConfig(keyFile, knownHostsFile string) (*ssh.ClientConfig, error) {
	key, err := os.ReadFile(filepath.Clean(keyFile)) // #nosec G304 -- key path from the operator's configuration
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("ssh key: %w", err)
	}
	hk, err := knownhosts.New(knownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("known_hosts: %w", err)
	}
	algos, err := knownAlgorithms(knownHostsFile)
	if err != nil {
		return nil, err
	}
	return &ssh.ClientConfig{
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hk, // unknown or changed host keys are refused
		// ask only for the key types known_hosts has: a server offering ECDSA first
		// would otherwise fail as a "key mismatch" against a recorded ed25519 key
		HostKeyAlgorithms: algos,
		Timeout:           15 * time.Second,
	}, nil
}

// knownAlgorithms: host key algorithms for the key types in a known_hosts file.
func knownAlgorithms(path string) ([]string, error) {
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- known_hosts path from the operator's configuration
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	add := func(a ...string) {
		for _, x := range a {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		typ := f[1]
		if strings.HasPrefix(f[0], "@") && len(f) >= 4 { // @cert-authority / @revoked
			typ = f[2]
		}
		switch typ {
		case ssh.KeyAlgoRSA:
			add(ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		default:
			add(typ)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("known_hosts %s has no keys", path)
	}
	return out, nil
}

func (p *SSHProbe) Items(ctx context.Context) ([]Item, []string) {
	type res struct {
		items []Item
		notes []string
	}
	results := make([]res, len(p.Targets))
	sem := make(chan struct{}, max(p.Parallel, 1))
	var wg sync.WaitGroup
	for i, t := range p.Targets {
		wg.Add(1)
		go func(i int, t Target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out, err := p.run(ctx, t)
			if err != nil {
				results[i] = res{notes: []string{t.Name + ": no access (" + err.Error() + ")"}}
				return
			}
			it, notes := probeItems(t.Name, out)
			results[i] = res{it, notes}
		}(i, t)
	}
	wg.Wait()
	var items []Item
	var notes []string
	for _, r := range results {
		items = append(items, r.items...)
		notes = append(notes, r.notes...)
	}
	return items, notes
}

func (p *SSHProbe) run(ctx context.Context, t Target) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	cfg := *p.Config
	cfg.User = t.User
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", t.Addr)
	if err != nil {
		return "", err
	}
	go func() { <-ctx.Done(); conn.Close() }()
	c, chans, reqs, err := ssh.NewClientConn(conn, t.Addr, &cfg)
	if err != nil {
		return "", err
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	s, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	var out bytes.Buffer
	s.Stdout = &limitWriter{w: &out, n: 4 << 20}
	// the forced command ignores what we ask for; ask for the probe anyway, so a
	// key installed without the restriction still runs only that
	if err := s.Run("atualiza-probe"); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("timeout after %s", p.Timeout)
		}
		return "", err
	}
	return out.String(), nil
}

type limitWriter struct {
	w io.Writer
	n int64
}

func (l *limitWriter) Write(b []byte) (int, error) {
	if l.n <= 0 {
		return len(b), nil
	}
	if int64(len(b)) > l.n {
		b = b[:l.n]
	}
	l.n -= int64(len(b))
	return l.w.Write(b)
}
