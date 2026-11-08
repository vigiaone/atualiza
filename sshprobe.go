package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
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

func parseTargets(rd io.Reader) ([]Target, error) {
	var out []Target
	sc := bufio.NewScanner(rd)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 2 || len(f) > 3 {
			return nil, fmt.Errorf("targets line %d: name address[:port] [user]", n)
		}
		t := Target{Name: f[0], Addr: f[1], User: "root"}
		if len(f) == 3 {
			t.User = f[2]
		}
		if _, _, err := net.SplitHostPort(t.Addr); err != nil {
			t.Addr = net.JoinHostPort(t.Addr, "22")
		}
		out = append(out, t)
	}
	return out, sc.Err()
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
