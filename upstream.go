package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Rule says where an image's releases live, when it isn't the obvious place
// (ghcr.io/<owner>/<repo> -> GitHub releases; anything else -> Docker Hub).
//
// Rules file, one per line, first match wins ("*" at the end matches a prefix,
// "{name}" in the target is the image's last path element):
//
//	ghcr.io/techarohq/anubis        github  TecharoHQ/anubis
//	lscr.io/linuxserver/*           hub     linuxserver/{name}
//	codeberg.org/forgejo/forgejo    gitea   https://codeberg.org|forgejo/forgejo
//	registry.example.org/team/app   gitlab  https://gitlab.example.org|team/app
//	registry.example.org/images/elk build   github elk-zone/elk
//	registry.example.org/*          custom
//	excalidraw/excalidraw           latest-only
//	helm/falco                      helm    https://falcosecurity.github.io/charts|falco
//	busybox                         ignore
//
// "build" is our own image of someone else's app: compared by base version
// (0.17.3-ours-2 against v0.17.4) and reported as CUSTOM / CUSTOM-BEHIND.
// "ignore" leaves the image out of the round altogether.
type Rule struct {
	Pattern string
	Kind    string // github | hub | gitea | gitlab | helm | build | custom | latest-only | ignore
	Target  string
	Build   string // for kind build: the source kind (github, hub, gitea, gitlab)
	// Web: added on the page, not by the operator: looked up without the saved host
	// tokens, so a web monitor can't read what only the token sees (private projects).
	Web bool
}

func (r Rule) match(name string) bool {
	if p, ok := strings.CutSuffix(r.Pattern, "*"); ok {
		return strings.HasPrefix(name, p)
	}
	return r.Pattern == name
}

func parseRules(rd io.Reader) ([]Rule, error) {
	var out []Rule
	sc := bufio.NewScanner(rd)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		r := Rule{Pattern: f[0]}
		if len(f) > 1 {
			r.Kind = f[1]
		}
		switch r.Kind {
		case "github", "hub", "gitea", "gitlab", "helm":
			if len(f) != 3 {
				return nil, fmt.Errorf("rules line %d: %s needs one target", n, r.Kind)
			}
			r.Target = f[2]
		case "build":
			if len(f) != 4 {
				return nil, fmt.Errorf("rules line %d: build needs a kind and a target", n)
			}
			r.Build, r.Target = f[2], f[3]
		case "custom", "latest-only", "ignore":
			if len(f) != 2 {
				return nil, fmt.Errorf("rules line %d: %s takes no target", n, r.Kind)
			}
		default:
			return nil, fmt.Errorf("rules line %d: unknown kind %q", n, r.Kind)
		}
		if (r.Kind == "gitea" || r.Kind == "gitlab" || r.Build == "gitea" || r.Build == "gitlab") && !strings.Contains(r.Target, "|") {
			return nil, fmt.Errorf("rules line %d: %s target is base-url|owner/repo", n, r.Kind)
		}
		if r.Kind == "helm" && !strings.Contains(r.Target, "|") {
			return nil, fmt.Errorf("rules line %d: helm target is repo-url|chart", n)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

func loadRules(path string) ([]Rule, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(filepath.Clean(path)) // #nosec G304 -- path from the operator's configuration
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseRules(f)
}

// where: the rule for an image, or the default one.
func where(rules []Rule, name string) Rule {
	for _, r := range rules {
		if r.match(name) {
			last := name[strings.LastIndex(name, "/")+1:]
			r.Target = strings.ReplaceAll(r.Target, "{name}", last)
			return r
		}
	}
	if rest, ok := strings.CutPrefix(name, "ghcr.io/"); ok {
		p := strings.SplitN(rest, "/", 3)
		if len(p) >= 2 {
			return Rule{Pattern: name, Kind: "github", Target: p[0] + "/" + p[1]}
		}
	}
	hub := strings.TrimPrefix(strings.TrimPrefix(name, "docker.io/"), "library/")
	return Rule{Pattern: name, Kind: "hub", Target: hub}
}

// repoPathRE: owner/repo of a Forgejo/Gitea repository, put in an API path as is.
var repoPathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// Upstream fetches release tags, at most once per (kind, target) in a round.
type Upstream struct {
	HTTP        *http.Client
	GitHubToken string
	// HubLogin "user:token": Docker Hub's API with an account (higher limits). Optional.
	HubLogin string
	// HostTokens: "gitlab@<host>" and "forgejo@<host>" -> token, sent only to that exact
	// host (a web monitor may name any public base URL), always in Authorization, which Go
	// drops when a redirect leaves the host.
	HostTokens map[string]string
	UserAgent  string
	Hub        string // Docker Hub API base (tests point it elsewhere)
	GitHub     string // GitHub API base

	// TTL > 0: tags fetched less than TTL ago (Cached, kept between rounds in the
	// data directory) are reused. Hourly rounds would otherwise hit Docker Hub's
	// anonymous limit; releases don't move that fast.
	TTL    time.Duration
	Cached map[string]CachedTags
	now    func() time.Time

	mu      sync.Mutex
	cache   map[string]result
	hubJWT  string // after the login, for the round
	hubErr  error
	hubOnce sync.Once
}

type noTokensKey struct{}

// usesCredential: whether a lookup would carry one (without logging in to find out).
func (u *Upstream) usesCredential(ctx context.Context, kind, target string) bool {
	if ctx.Value(noTokensKey{}) != nil {
		return false
	}
	switch kind {
	case "github":
		return u.GitHubToken != ""
	case "hub":
		return u.HubLogin != ""
	}
	return u.authFor(ctx, kind, target) != ""
}

// withoutHostTokens marks lookups made for a web monitor.
func withoutHostTokens(ctx context.Context) context.Context {
	return context.WithValue(ctx, noTokensKey{}, true)
}

// authFor is the Authorization a lookup carries ("" = none). Lookups for web monitors
// carry none: a credential may see more than the public (a fine-grained GitHub token,
// a GitLab token on private projects), and a web monitor must not read that.
func (u *Upstream) authFor(ctx context.Context, kind, target string) string {
	if ctx.Value(noTokensKey{}) != nil {
		return ""
	}
	base, _, _ := strings.Cut(target, "|")
	switch kind {
	case "github":
		if u.GitHubToken != "" {
			return "Bearer " + u.GitHubToken
		}
	case "hub":
		return u.hubAuth(ctx)
	case "gitlab":
		if t := u.hostToken("gitlab", base); t != "" {
			return "Bearer " + t
		}
	case "gitea":
		if t := u.hostToken("forgejo", base); t != "" {
			return "token " + t
		}
	}
	return ""
}

// hostToken is the saved token for a service at base's host, if any.
func (u *Upstream) hostToken(service, base string) string {
	p, err := url.Parse(base)
	if err != nil || p.Scheme != "https" || u.HostTokens == nil {
		return ""
	}
	return u.HostTokens[service+"@"+strings.ToLower(p.Host)]
}

// hubAuth logs in to Docker Hub once per round (when an account is saved).
func (u *Upstream) hubAuth(ctx context.Context) string {
	if u.HubLogin == "" {
		return ""
	}
	u.hubOnce.Do(func() {
		user, token, _ := strings.Cut(u.HubLogin, ":")
		u.hubJWT, u.hubErr = hubLogin(ctx, u.HTTP, u.Hub, u.UserAgent, user, token)
	})
	if u.hubErr != nil {
		return "" // anonymous, as without an account
	}
	return "Bearer " + u.hubJWT
}

// hubLogin exchanges a Docker Hub username and access token for a short-lived JWT.
func hubLogin(ctx context.Context, hc *http.Client, base, ua, user, token string) (string, error) {
	body, _ := json.Marshal(map[string]string{"identifier": user, "secret": token})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v2/auth/token", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	resp, err := hc.Do(req)
	if err != nil {
		return "", errors.New("docker hub login: no answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("docker hub login: status %d", resp.StatusCode)
	}
	var d struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil || d.AccessToken == "" {
		return "", errors.New("docker hub login: no token")
	}
	return d.AccessToken, nil
}

// CachedTags: one upstream's tags and when they were fetched.
type CachedTags struct {
	At   time.Time `json:"at"`
	Tags []string  `json:"tags"`
}

func loadCache(path string) map[string]CachedTags {
	m := map[string]CachedTags{}
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- data dir from the operator's configuration
	if err == nil {
		_ = json.Unmarshal(b, &m) // a broken cache is just an empty one
	}
	return m
}

type result struct {
	tags []string
	err  error
}

var (
	errNotFound = errors.New("not found")
	errTooLarge = errors.New("the answer is larger than atualiza reads")
)

var (
	userinfoRE = regexp.MustCompile(`//[^/\s|"]*@`)
	queryRE    = regexp.MustCompile(`\?[^\s|"]*`)
)

// logURLs drops what may be a credential from the addresses in a log line: the user and password
// before the host, and the query.
func logURLs(s string) string {
	return queryRE.ReplaceAllString(userinfoRE.ReplaceAllString(s, "//"), "")
}

// maxAnswer is how much of an upstream's JSON answer is read.
const maxAnswer = 8 << 20

func (u *Upstream) once(key string, f func() ([]string, error)) ([]string, error) {
	u.mu.Lock()
	if u.cache == nil {
		u.cache = map[string]result{}
	}
	if r, ok := u.cache[key]; ok {
		u.mu.Unlock()
		return r.tags, r.err
	}
	u.mu.Unlock()
	t, err := f()
	u.mu.Lock()
	u.cache[key] = result{t, err}
	u.mu.Unlock()
	return t, err
}

// Tags of a source kind/target, newest first as the upstream lists them. Only
// strings that look like a tag get through: a release name is free text upstream,
// and it ends up in a direct message (an "@" there would mention someone).
func (u *Upstream) Tags(ctx context.Context, kind, target string) ([]string, error) {
	k := kind + " " + target
	if u.usesCredential(ctx, kind, target) {
		k += " (with token)" // never shared with a lookup made without it
	}
	return u.once(k, func() ([]string, error) {
		now := time.Now()
		if u.now != nil {
			now = u.now()
		}
		u.mu.Lock()
		c, ok := u.Cached[k]
		u.mu.Unlock()
		if ok && u.TTL > 0 && now.Sub(c.At) < u.TTL {
			return c.Tags, nil
		}
		t, err := u.fetchTags(ctx, kind, target)
		t = validTags(t)
		if err != nil && !errors.Is(err, errNotFound) {
			log.Print(logURLs(fmt.Sprintf("upstream %s %s: %v", kind, target, err))) // the image shows "?": say why
		}
		if err != nil && ok {
			// upstream down or rate limited (GitHub: 60/hour without a token): old
			// tags are better than losing the image from the round
			return c.Tags, nil
		}
		if err == nil && u.TTL > 0 {
			u.mu.Lock()
			if u.Cached == nil {
				u.Cached = map[string]CachedTags{}
			}
			u.Cached[k] = CachedTags{At: now, Tags: t}
			u.mu.Unlock()
		}
		return t, err
	})
}

var tagCharsRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)

func validTags(in []string) []string {
	out := in[:0]
	for _, t := range in {
		if tagCharsRE.MatchString(t) {
			out = append(out, t)
		}
	}
	return out
}

func (u *Upstream) fetchTags(ctx context.Context, kind, target string) ([]string, error) {
	{
		switch kind {
		case "hub":
			return u.hubTags(ctx, target)
		case "github":
			return u.githubTags(ctx, target)
		case "gitea":
			base, repo, _ := strings.Cut(target, "|")
			if !repoPathRE.MatchString(repo) || strings.Contains(repo, "..") {
				return nil, fmt.Errorf("bad repository %q", repo)
			}
			return u.giteaTags(ctx, base, repo)
		case "gitlab":
			base, repo, _ := strings.Cut(target, "|")
			return u.gitlabTags(ctx, base, repo)
		case "helm":
			base, chart, _ := strings.Cut(target, "|")
			if !strings.HasPrefix(base, "https://") || !chartNameRE.MatchString(chart) {
				return nil, fmt.Errorf("bad helm source %q", target)
			}
			return u.helmTags(ctx, base, chart)
		}
		return nil, fmt.Errorf("unknown source %q", kind)
	}
}

func (u *Upstream) getJSON(ctx context.Context, rawURL string, auth string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", u.UserAgent)
	req.Header.Set("Accept", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", strings.SplitN(rawURL, "?", 2)[0], resp.StatusCode)
	}
	body := &io.LimitedReader{R: resp.Body, N: maxAnswer}
	if err := json.NewDecoder(body).Decode(v); err != nil {
		if body.N <= 0 {
			return errTooLarge
		}
		return err
	}
	return nil
}

func (u *Upstream) hubTags(ctx context.Context, repo string) ([]string, error) {
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	next := u.Hub + "/v2/repositories/" + repo + "/tags/?page_size=100&ordering=last_updated"
	var tags []string
	for page := 0; page < 3 && next != ""; page++ {
		var d struct {
			Next    string `json:"next"`
			Results []struct {
				Name string `json:"name"`
			} `json:"results"`
		}
		if err := u.getJSON(ctx, next, u.authFor(ctx, "hub", repo), &d); err != nil {
			return nil, err
		}
		for _, r := range d.Results {
			tags = append(tags, r.Name)
		}
		next = d.Next
	}
	return tags, nil
}

type release struct {
	Tag        string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
}

func stable(rs []release) []string {
	var out []string
	for _, r := range rs {
		if !r.Prerelease && !r.Draft {
			out = append(out, r.Tag)
		}
	}
	return out
}

func (u *Upstream) githubTags(ctx context.Context, repo string) ([]string, error) {
	// a project with hundreds of files per release (openbao: 20 MB for 30) goes over what is
	// read: its latest releases are enough
	var rs []release
	err := errTooLarge
	for _, n := range []int{30, 10, 3} {
		if !errors.Is(err, errTooLarge) {
			break
		}
		rs = nil
		err = u.getJSON(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=%d", u.GitHub, repo, n), u.authFor(ctx, "github", repo), &rs)
	}
	if err != nil {
		return nil, err
	}
	return stable(rs), nil
}

func (u *Upstream) giteaTags(ctx context.Context, base, repo string) ([]string, error) {
	var rs []release
	if err := u.getJSON(ctx, strings.TrimRight(base, "/")+"/api/v1/repos/"+repo+"/releases?limit=30", u.authFor(ctx, "gitea", base+"|"+repo), &rs); err != nil {
		return nil, err
	}
	return stable(rs), nil
}

func (u *Upstream) gitlabTags(ctx context.Context, base, project string) ([]string, error) {
	var rs []struct {
		Tag      string `json:"tag_name"`
		Upcoming bool   `json:"upcoming_release"`
	}
	p := url.PathEscape(project)
	if err := u.getJSON(ctx, strings.TrimRight(base, "/")+"/api/v4/projects/"+p+"/releases?per_page=30", u.authFor(ctx, "gitlab", base+"|"+project), &rs); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rs {
		if !r.Upcoming {
			out = append(out, r.Tag)
		}
	}
	return out, nil
}

// Check one image: where its releases live, fetch them, classify.
func (u *Upstream) Check(ctx context.Context, rules []Rule, name, cur string) Verdict {
	r := where(rules, name)
	if r.Web {
		ctx = withoutHostTokens(ctx)
	}
	switch r.Kind {
	case "custom":
		return Verdict{Status: StCustom}
	case "latest-only":
		return Verdict{Status: StLatestOnly}
	case "build":
		tags, err := u.Tags(ctx, r.Build, r.Target)
		if err != nil {
			return Verdict{Status: StCustom, Latest: "?"}
		}
		return classifyCustom(cur, tags)
	}
	tags, err := u.Tags(ctx, r.Kind, r.Target)
	// a project with no GitHub releases: fall back to the Docker Hub tags of the same name
	if r.Kind == "github" && (err == nil && len(tags) == 0 || errors.Is(err, errNotFound)) && !strings.Contains(name, ".") {
		tags, err = u.Tags(ctx, "hub", name)
	}
	if errors.Is(err, errNotFound) && r.Kind == "hub" && !strings.HasPrefix(name, helmPrefix) {
		return Verdict{Status: StLocal} // built on the host ("pwgen:local")
	}
	if err != nil {
		return Verdict{Status: StUnknown}
	}
	return classify(cur, tags)
}

func parseRulesString(s string) ([]Rule, error) { return parseRules(strings.NewReader(s)) }

// chartNameRE: a Helm chart name, as it appears in a repository index.
var chartNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)

// helmTags: every version of a chart in a Helm repository's index.yaml, newest first.
// The index is read line by line (helm writes it with a fixed layout: entry names at two
// spaces, chart fields at four), so no YAML library is needed; GitHub releases are not
// used because a repository of many charts pushes a chart's releases off the first page.
func (u *Upstream) helmTags(ctx context.Context, base, chart string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/index.yaml", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", u.UserAgent)
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s/index.yaml: status %d", base, resp.StatusCode)
	}
	return helmIndexVersions(io.LimitReader(resp.Body, 64<<20), chart)
}

func helmIndexVersions(rd io.Reader, chart string) ([]string, error) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	in, found := false, false
	var out []string
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \r")
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(line, ":") && !strings.HasPrefix(line, "  -") {
			in = strings.TrimSuffix(strings.TrimSpace(line), ":") == chart
			found = found || in
			continue
		}
		if !strings.HasPrefix(line, "  ") && line != "" {
			in = false // left "entries:" (generated:, apiVersion: ...)
			continue
		}
		if !in {
			continue
		}
		t := strings.TrimSpace(line)
		t = strings.TrimPrefix(t, "- ")
		if v, ok := strings.CutPrefix(t, "version: "); ok && (strings.HasPrefix(line, "    version:") || strings.HasPrefix(line, "  - version:")) {
			out = append(out, strings.Trim(v, `"'`))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, errNotFound
	}
	return out, nil
}
