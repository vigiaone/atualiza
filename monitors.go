package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Monitors added on the web page (ATUALIZA_MONITORS, a JSON file). They are the same two
// things as the files: an image rule (which upstream an image is compared with) or a watch
// entry (software that isn't a container image). Each one is validated by rendering it as
// the line it would be in the file and parsing that line, so the web can't express
// anything the files can't. In a round the files come first: a file rule matches before
// a web one, and a web watch entry with the name of a file entry is skipped.
type Monitor struct {
	ID      string    `json:"id"`
	Type    string    `json:"type"` // image | project
	Pattern string    `json:"pattern,omitempty"`
	Kind    string    `json:"kind"`
	Build   string    `json:"build,omitempty"` // kind build: where the base version's releases are
	Target  string    `json:"target,omitempty"`
	Name    string    `json:"name,omitempty"`    // project
	Current string    `json:"current,omitempty"` // project: version or json:https://...#field
	Note    string    `json:"note,omitempty"`
	Paused  bool      `json:"paused,omitempty"`
	Author  string    `json:"author"`
	Created time.Time `json:"created"`
}

// Line is the monitor as a line of the rules or watch file.
func (m Monitor) Line() string {
	if m.Type == "project" {
		return strings.Join([]string{m.Name, m.Current, m.Kind, m.Target}, "   ")
	}
	f := []string{m.Pattern, m.Kind}
	if m.Kind == "build" {
		f = append(f, m.Build)
	}
	if m.Target != "" {
		f = append(f, m.Target)
	}
	return strings.Join(f, "   ")
}

func (m Monitor) rule() Rule {
	rs, _ := parseRulesString(m.Line())
	if len(rs) == 1 {
		return rs[0]
	}
	return Rule{}
}

func (m Monitor) watch() Watch {
	ws, _ := parseWatch(strings.NewReader(m.Line()))
	if len(ws) == 1 {
		return ws[0]
	}
	return Watch{}
}

var errMonitor = errors.New("invalid monitor")

// validate checks a monitor from the web: no field can smuggle a second field or a comment,
// the line parses, and every URL is https to a public host.
func (m Monitor) validate() error {
	// visible ASCII only: the parsers split on any Unicode space (strings.Fields), so a
	// no-break space would let one field slip into the next and skip the checks below
	for _, v := range []string{m.Pattern, m.Kind, m.Build, m.Target, m.Name, m.Current} {
		if len(v) > 300 || strings.IndexFunc(v, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
			return fmt.Errorf("%w: spaces, other characters or too long", errMonitor)
		}
	}
	if len(m.Note) > 200 || strings.ContainsAny(m.Note, "\r\n") {
		return fmt.Errorf("%w: note", errMonitor)
	}
	switch m.Type {
	case "image":
		if m.Pattern == "" || strings.Contains(m.Pattern, "#") || m.Kind == "custom" {
			return fmt.Errorf("%w: image", errMonitor)
		}
		if _, err := parseRulesString(m.Line()); err != nil {
			return fmt.Errorf("%w: %v", errMonitor, err)
		}
	case "project":
		if m.Name == "" || strings.HasPrefix(m.Name, "#") || strings.Contains(m.Name, "#") {
			return fmt.Errorf("%w: name", errMonitor)
		}
		if _, err := parseWatch(strings.NewReader(m.Line())); err != nil {
			return fmt.Errorf("%w: %v", errMonitor, err)
		}
		if spec, ok := strings.CutPrefix(m.Current, "json:"); ok {
			u, _, _ := strings.Cut(spec, "#")
			if err := publicHTTPS(u); err != nil {
				return err
			}
		} else if !tagCharsRE.MatchString(m.Current) {
			return fmt.Errorf("%w: version", errMonitor)
		}
	default:
		return fmt.Errorf("%w: type", errMonitor)
	}
	// the line, parsed back, must be exactly these fields: what a round uses is what was checked
	if m.Type == "image" {
		if r := m.rule(); r.Pattern != m.Pattern || r.Kind != m.Kind || r.Build != m.Build || r.Target != m.Target {
			return fmt.Errorf("%w: fields", errMonitor)
		}
	} else if w := m.watch(); w.Name != m.Name || w.Current != m.Current || w.Kind != m.Kind || w.Target != m.Target {
		return fmt.Errorf("%w: fields", errMonitor)
	}
	if base, _, ok := strings.Cut(m.Target, "|"); ok {
		if err := publicHTTPS(base); err != nil {
			return err
		}
	}
	return nil
}

// publicHTTPS: an https URL whose host is a name (or a public address). Where the name
// points is checked again at connection time (publicOnly).
func publicHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: URLs must be https://host/...", errMonitor)
	}
	if a, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil && !publicAddr(a) {
		return fmt.Errorf("%w: not a public address", errMonitor)
	}
	if h := strings.ToLower(u.Hostname()); h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".local") {
		return fmt.Errorf("%w: not a public host", errMonitor)
	}
	return nil
}

// notPublic: everything that is not plainly a public host, including the IPv6 prefixes
// that carry an IPv4 address (NAT64, 6to4, Teredo) and the reserved/documentation ranges.
var notPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/8", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32",
		"2002::/16", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// publicOnly is a dial check: connections only to public addresses, whatever a name
// resolved to (DNS rebinding included). Used for every request a web monitor can steer.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(host)
	if err != nil || !publicAddr(a) {
		return fmt.Errorf("refusing to connect to %s: not a public address", host)
	}
	return nil
}

// publicClient: an HTTP client that only reaches public addresses (no proxy from the
// environment, no redirects to elsewhere it can't check: each hop dials through the check).
func publicClient(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         d.DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        10,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme != "https" {
				return errors.New("redirect refused")
			}
			return nil
		},
	}
}

// errFileTaken: the monitor names what the config file already sets (a project of the
// watch list, an image pattern of the rules). The file comes first in a round, so the web
// monitor would never be used.
var errFileTaken = errors.New("managed by the file")

// conflict checks m against the other web monitors and the file's lists, the same way for the
// page and the API (decision 0004): a project name and an image pattern are each unique
// (without regard to case) among the web monitors, so a client can find a monitor by them;
// one the file has is errFileTaken. m's own id is skipped (a change keeps its name).
func conflict(ms []Monitor, m Monitor, file *Files) error {
	if file != nil {
		if m.Type == "project" {
			for _, w := range file.Watches {
				if strings.EqualFold(w.Name, m.Name) {
					return errFileTaken
				}
			}
		} else {
			for _, r := range file.Rules {
				if strings.EqualFold(r.Pattern, m.Pattern) {
					return errFileTaken
				}
			}
		}
	}
	for _, o := range ms {
		if o.ID == m.ID || o.Type != m.Type {
			continue
		}
		if m.Type == "project" && strings.EqualFold(o.Name, m.Name) || m.Type != "project" && strings.EqualFold(o.Pattern, m.Pattern) {
			return errDuplicate
		}
	}
	return nil
}

func newMonitorID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// --- the file ------------------------------------------------------------------------

func loadMonitors(path string) ([]Monitor, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- path from the operator's configuration
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ms []Monitor
	if err := json.Unmarshal(b, &ms); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return ms, nil
}

// mergeMonitors adds the active web monitors to what came from the files.
// roundLists: the rules and watches of one round, the file's first (the first matching rule
// wins), then the web monitors (Web set). It merges into copies: files may be the worker's
// loaded config, shared by every round.
func roundLists(files *Files, watchOn bool, ms []Monitor) ([]Rule, []Watch) {
	var ws []Watch
	if watchOn {
		ws = slices.Clone(files.Watches)
	}
	return mergeMonitors(slices.Clone(files.Rules), ws, ms)
}

func mergeMonitors(rules []Rule, watches []Watch, ms []Monitor) ([]Rule, []Watch) {
	names := map[string]bool{}
	for _, w := range watches {
		names[w.Name] = true
	}
	for _, m := range ms {
		if m.Paused || m.validate() != nil {
			continue
		}
		switch m.Type {
		case "image":
			r := m.rule()
			r.Web = true
			rules = append(rules, r)
		case "project":
			if w := m.watch(); !names[w.Name] {
				w.Web = true
				names[w.Name] = true
				watches = append(watches, w)
			}
		}
	}
	return rules, watches
}

// webWatchBudget is the time all the web monitors' JSON sources get in one round: monitors
// pointing at a slow server cannot hold the round; the ones not read in time become notes.
const webWatchBudget = 5 * time.Minute

// webWatchItems: like watchItems, but a JSON version source is read through publicClient.
func webWatchItems(ctx context.Context, ws []Watch, ua string) ([]Item, []string) {
	ctx, cancel := context.WithTimeout(ctx, webWatchBudget)
	defer cancel()
	return watchItems(ctx, ws, publicClient(30*time.Second), ua)
}
