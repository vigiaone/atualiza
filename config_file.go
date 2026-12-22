package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"gitlab.gutocarvalho.net/open/base/goweb/confkit"
)

// atualiza.yaml (decisions 0003 and 0007) holds the operator's lists, the rules (where each
// image's releases are), the watch list (software outside containers) and the SSH targets with
// their skips, and, since 1.0, every setting that is not a secret (the second half of this
// file). Each list entry is written back as the line the old text files held and read by the
// same parser, so the checks, the order (the first rule that matches an image wins) and the
// defaults are those of the text files (atualiza config import still converts them).

// Files is what the operator's lists hold, from either form.
type Files struct {
	Rules   []Rule
	Watches []Watch
	Targets []Target
	Skips   []Skip
	// the entries as lines, for the page (it lists them read-only and opens one as a model)
	RuleLines, WatchLines []string
}

// configYAML is atualiza.yaml. Secrets never go here: tokens and keys stay in the environment,
// and a *_env key names the variable that holds one. The settings' sections are in
// config_settings.go.
type configYAML struct {
	Lang     *string     `yaml:"lang,omitempty"`
	Timezone *string     `yaml:"timezone,omitempty"`
	Worker   *workerYAML `yaml:"worker,omitempty"`
	Panel    *panelYAML  `yaml:"panel,omitempty"`

	Targets []targetYAML `yaml:"targets"`
	Skip    []skipYAML   `yaml:"skip"`
	Rules   []ruleYAML   `yaml:"rules"`
	Watch   []watchYAML  `yaml:"watch"`
}

type targetYAML struct {
	Name    string `yaml:"name"`
	Address string `yaml:"address"`
	User    string `yaml:"user,omitempty"`
	Note    string `yaml:"note,omitempty"`
}

type skipYAML struct {
	Where      string   `yaml:"where"`                // target/guest, "-" for the host itself
	Containers []string `yaml:"containers,omitempty"` // globs; none: every container
	Note       string   `yaml:"note,omitempty"`
}

type ruleYAML struct {
	Pattern string `yaml:"pattern"`
	Kind    string `yaml:"kind"`
	Build   string `yaml:"build,omitempty"` // kind build: where the base version's releases are
	Target  string `yaml:"target,omitempty"`
	Note    string `yaml:"note,omitempty"`
}

type watchYAML struct {
	Name    string `yaml:"name"`
	Current string `yaml:"current"`
	Kind    string `yaml:"kind"`
	Target  string `yaml:"target"`
	Note    string `yaml:"note,omitempty"`
}

// field checks one value that becomes a word of a line: no spaces (they split words) and no
// "#" (it starts a comment), except where the line format allows one (json:<url>#<field>).
func field(where, name, v string, required, hashOK bool) error {
	if v == "" {
		if required {
			return fmt.Errorf("%s: %s is required", where, name)
		}
		return nil
	}
	if strings.IndexFunc(v, unicode.IsSpace) >= 0 {
		return fmt.Errorf("%s: %s has a space", where, name)
	}
	if strings.HasPrefix(v, "#") || (!hashOK && strings.Contains(v, "#")) {
		return fmt.Errorf("%s: %s has a #", where, name)
	}
	return nil
}

// stripLine drops the parser's own "line 1: " prefix: the YAML error names the entry instead.
func stripLine(err error) string {
	s := err.Error()
	if i := strings.Index(s, "line 1: "); i >= 0 {
		return s[i+len("line 1: "):]
	}
	return s
}

// ParseConfigFile reads atualiza.yaml's lists (strict: unknown keys refused, values never
// echoed in errors beyond the entry's name). The settings are checked too (their shape:
// parseFile), so `config check` refuses what the worker would.
func ParseConfigFile(name string, data []byte) (*Files, error) {
	l, err := parseFile(name, data)
	if err != nil {
		return nil, err
	}
	return l.files, nil
}

// parseLists turns the decoded lists into Files.
func parseLists(name string, y *configYAML) (*Files, error) {
	f := &Files{}
	for i, r := range y.Rules {
		where := fmt.Sprintf("%s: rules[%d]", name, i)
		if r.Pattern != "" {
			where += " (" + r.Pattern + ")"
		}
		for _, x := range []struct{ n, v string }{{"pattern", r.Pattern}, {"kind", r.Kind}, {"build", r.Build}, {"target", r.Target}} {
			if err := field(where, x.n, x.v, x.n == "pattern" || x.n == "kind", false); err != nil {
				return nil, err
			}
		}
		line := strings.Join(nonEmpty(r.Pattern, r.Kind, r.Build, r.Target), " ")
		rs, err := parseRules(strings.NewReader(line))
		if err != nil {
			return nil, fmt.Errorf("%s: %s", where, stripLine(err))
		}
		f.Rules = append(f.Rules, rs...)
		f.RuleLines = append(f.RuleLines, line)
	}
	names := map[string]int{}
	for i, w := range y.Watch {
		where := fmt.Sprintf("%s: watch[%d]", name, i)
		if w.Name != "" {
			where += " (" + w.Name + ")"
		}
		for _, x := range []struct {
			n, v   string
			hashOK bool
		}{{"name", w.Name, false}, {"current", w.Current, true}, {"kind", w.Kind, false}, {"target", w.Target, false}} {
			if err := field(where, x.n, x.v, true, x.hashOK); err != nil {
				return nil, err
			}
		}
		if j, dup := names[w.Name]; dup {
			return nil, fmt.Errorf("%s: name already used by watch[%d]", where, j)
		}
		names[w.Name] = i
		line := strings.Join([]string{w.Name, w.Current, w.Kind, w.Target}, " ")
		ws, err := parseWatch(strings.NewReader(line))
		if err != nil {
			return nil, fmt.Errorf("%s: %s", where, stripLine(err))
		}
		f.Watches = append(f.Watches, ws...)
		f.WatchLines = append(f.WatchLines, line)
	}
	// targets and skips are read together: a skip must name a target
	var lines, labels []string
	for i, t := range y.Targets {
		where := fmt.Sprintf("%s: targets[%d]", name, i)
		if t.Name != "" {
			where += " (" + t.Name + ")"
		}
		for _, x := range []struct{ n, v string }{{"name", t.Name}, {"address", t.Address}, {"user", t.User}} {
			if err := field(where, x.n, x.v, x.n != "user", false); err != nil {
				return nil, err
			}
		}
		if t.Name == "skip" {
			return nil, fmt.Errorf("%s: skip is not a target name", where)
		}
		lines, labels = append(lines, strings.Join(nonEmpty(t.Name, t.Address, t.User), " ")), append(labels, where)
	}
	for i, s := range y.Skip {
		where := fmt.Sprintf("%s: skip[%d]", name, i)
		if s.Where != "" {
			where += " (" + s.Where + ")"
		}
		if err := field(where, "where", s.Where, true, false); err != nil {
			return nil, err
		}
		for _, g := range s.Containers {
			if err := field(where, "containers", g, true, false); err != nil {
				return nil, err
			}
		}
		lines, labels = append(lines, strings.Join(append([]string{"skip", s.Where}, s.Containers...), " ")), append(labels, where)
	}
	ts, sk, err := parseTargetsFile(strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		// "targets line N: ..." names the N-th entry
		msg := err.Error()
		var n int
		if _, scanErr := fmt.Sscanf(msg, "targets line %d:", &n); scanErr == nil && n >= 1 && n <= len(labels) {
			_, rest, _ := strings.Cut(msg, ": ")
			return nil, fmt.Errorf("%s: %s", labels[n-1], rest)
		}
		return nil, fmt.Errorf("%s: %s", name, msg)
	}
	f.Targets, f.Skips = ts, sk
	return f, nil
}

func nonEmpty(v ...string) []string {
	var out []string
	for _, s := range v {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// loadTextFiles reads the three files of 0.11 and before (each optional).
func loadTextFiles(rulesFile, watchFile, targetsFile string) (*Files, error) {
	f := &Files{}
	var err error
	if f.Rules, err = loadRules(rulesFile); err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	if f.RuleLines, err = fileLines(rulesFile); err != nil {
		return nil, err
	}
	if watchFile != "" {
		b, err := os.ReadFile(filepath.Clean(watchFile)) // #nosec G304 -- path from the operator's configuration
		if err != nil {
			return nil, err
		}
		if f.Watches, err = parseWatch(strings.NewReader(string(b))); err != nil {
			return nil, err
		}
		if f.WatchLines, err = fileLines(watchFile); err != nil {
			return nil, err
		}
	}
	if targetsFile != "" {
		b, err := os.ReadFile(filepath.Clean(targetsFile)) // #nosec G304 -- path from the operator's configuration
		if err != nil {
			return nil, err
		}
		if f.Targets, f.Skips, err = parseTargetsFile(strings.NewReader(string(b))); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// fileLines: the entries of a rules or watch file, comments and blank lines left out.
func fileLines(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- path from the operator's configuration
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			l, _, _ = strings.Cut(l, " #")
			out = append(out, strings.Join(strings.Fields(l), " "))
		}
	}
	return out, nil
}

// files: the operator's lists for this round. The worker sets c.loaded from the file it keeps
// reloading, the command line from the file it read at start; otherwise (tests) the file is
// read now.
func (c *config) files() (*Files, error) {
	if c.loaded != nil {
		return c.loaded, nil
	}
	if c.configFile == "" {
		return &Files{}, nil
	}
	b, err := confkit.Read(c.configFile)
	if err != nil {
		return nil, err
	}
	return ParseConfigFile(c.configFile, b)
}
