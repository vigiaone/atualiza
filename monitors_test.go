package main

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

func TestMonitorValidate(t *testing.T) {
	good := []Monitor{
		{Type: "image", Pattern: "ghcr.io/goauthentik/server", Kind: "github", Target: "goauthentik/authentik"},
		{Type: "image", Pattern: "lscr.io/linuxserver/*", Kind: "hub", Target: "linuxserver/{name}"},
		{Type: "image", Pattern: "excalidraw/excalidraw", Kind: "latest-only"},
		{Type: "image", Pattern: "registry.example/images/elk", Kind: "build", Build: "github", Target: "elk-zone/elk"},
		{Type: "image", Pattern: "codeberg.org/forgejo/forgejo", Kind: "gitea", Target: "https://codeberg.org|forgejo/forgejo"},
		{Type: "project", Name: "proxmox-ve", Current: "9.1.4", Kind: "github", Target: "proxmox/pve-manager"},
		{Type: "project", Name: "pmg", Current: "json:https://pmg.example.org/api/version#data.version", Kind: "gitlab", Target: "https://gitlab.com|pmg/pmg"},
	}
	for _, m := range good {
		if err := m.validate(); err != nil {
			t.Errorf("%s: %v", m.Line(), err)
		}
	}
	bad := map[string]Monitor{
		"second field smuggled": {Type: "image", Pattern: "x github evil/repo", Kind: "hub", Target: "a/b"},
		"comment smuggled":      {Type: "image", Pattern: "x#y", Kind: "hub", Target: "a/b"},
		"newline in note":       {Type: "image", Pattern: "x", Kind: "hub", Target: "a/b", Note: "a\nb"},
		"unknown kind":          {Type: "image", Pattern: "x", Kind: "shell", Target: "a/b"},
		"custom from web":       {Type: "image", Pattern: "registry.example/*", Kind: "custom"},
		"http base":             {Type: "image", Pattern: "x", Kind: "gitea", Target: "http://codeberg.org|a/b"},
		"private base":          {Type: "image", Pattern: "x", Kind: "gitlab", Target: "https://10.0.0.5|a/b"},
		"localhost json":        {Type: "project", Name: "p", Current: "json:https://localhost/v#x", Kind: "github", Target: "a/b"},
		"loopback json":         {Type: "project", Name: "p", Current: "json:https://127.0.0.1/v#x", Kind: "github", Target: "a/b"},
		"http json":             {Type: "project", Name: "p", Current: "json:http://example.org/v#x", Kind: "github", Target: "a/b"},
		"bad version":           {Type: "project", Name: "p", Current: "<b>", Kind: "github", Target: "a/b"},
		"comment name":          {Type: "project", Name: "#p", Current: "1.0", Kind: "github", Target: "a/b"},
		"no type":               {Pattern: "x", Kind: "hub", Target: "a/b"},
	}
	for name, m := range bad {
		if m.validate() == nil {
			t.Errorf("%s accepted: %q", name, m.Line())
		}
	}
}

func TestUpstreamTarget(t *testing.T) {
	for _, c := range []struct{ kind, in, want string }{
		{"github", "https://github.com/goauthentik/authentik", "goauthentik/authentik"},
		{"github", "goauthentik/authentik", "goauthentik/authentik"},
		{"github", "https://github.com/a/b.git", "a/b"},
		{"gitlab", "https://gitlab.com/gitlab-org/omnibus-gitlab/", "https://gitlab.com|gitlab-org/omnibus-gitlab"},
		{"gitea", "https://codeberg.org/forgejo/forgejo", "https://codeberg.org|forgejo/forgejo"},
		{"hub", "https://hub.docker.com/r/linuxserver/nginx", "linuxserver/nginx"},
	} {
		if got, err := upstreamTarget(c.kind, c.in); err != nil || got != c.want {
			t.Errorf("%s %s: %q %v", c.kind, c.in, got, err)
		}
	}
	for _, c := range [][2]string{{"github", "https://gitlab.com/a/b"}, {"gitea", "forgejo/forgejo"}, {"github", ""}} {
		if _, err := upstreamTarget(c[0], c[1]); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}

func TestPublicOnly(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "192.168.99.38", "172.31.250.2", "169.254.169.254", "100.64.0.1", "::1", "fd00::1", "fe80::1", "0.0.0.0",
		"64:ff9b::a00:1", "64:ff9b::7f00:1", "2002:a00:1::1", "2001:0:a00:1::1", "198.18.0.1", "192.0.0.8", "240.0.0.1", "203.0.113.5", "2001:db8::1", "::ffff:127.0.0.1"} {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s counted as public", a)
		}
		if publicOnly("tcp", a+":443", nil) == nil && !strings.Contains(a, ":") {
			t.Errorf("dial to %s allowed", a)
		}
	}
	for _, a := range []string{"140.82.112.3", "2606:4700::1111"} {
		if !publicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s not public", a)
		}
	}
}

func TestMergeMonitors(t *testing.T) {
	file, _ := parseRulesString("ghcr.io/x/app   github   file/app\n")
	fileW := []Watch{{Name: "pve", Current: "9.0", Kind: "github", Target: "proxmox/pve-manager"}}
	ms := []Monitor{
		{Type: "image", Pattern: "ghcr.io/x/app", Kind: "github", Target: "web/app"},
		{Type: "image", Pattern: "ghcr.io/y/other", Kind: "github", Target: "web/other"},
		{Type: "image", Pattern: "ghcr.io/z/paused", Kind: "github", Target: "web/paused", Paused: true},
		{Type: "project", Name: "pve", Current: "8.0", Kind: "github", Target: "web/pve"},
		{Type: "project", Name: "pmg", Current: "8.2", Kind: "github", Target: "web/pmg"},
	}
	rules, ws := mergeMonitors(file, fileW, ms)
	if where(rules, "ghcr.io/x/app").Target != "file/app" {
		t.Error("the file rule must win")
	}
	if where(rules, "ghcr.io/y/other").Target != "web/other" {
		t.Error("web rule missing")
	}
	if where(rules, "ghcr.io/z/paused").Target == "web/paused" {
		t.Error("paused monitor in the round")
	}
	if len(ws) != 2 || ws[0].Target != "proxmox/pve-manager" || ws[1].Name != "pmg" {
		t.Errorf("watches: %+v", ws)
	}
}

// --- the page ---------------------------------------------------------------------------

func monitorsServer(t *testing.T) (*httptest.Server, string, *auth.Local) {
	return monitorsServerWith(t, true)
}

// monitorsServerWith: rulesFile true has the worker publish one rule from its file (the page
// lists what the worker publishes); false, nothing published yet.
func monitorsServerWith(t *testing.T, rulesFile bool) (*httptest.Server, string, *auth.Local) {
	dir := testDir(t)
	writeJSON(filepath.Join(dir, "report.json"), Report{At: time.Now()})
	writeJSON(filepath.Join(dir, "state.json"), State{})
	for k, v := range map[string]string{
		"ATUALIZA_AUTH": "local", "ATUALIZA_BASE_URL": "https://x.example", "ATUALIZA_SECRET": strings.Repeat("s", 32),
		"ATUALIZA_AUTH_KEY": strings.Repeat("k", 32), "ATUALIZA_DATA": dir, "ATUALIZA_LANG": "en",
	} {
		t.Setenv(k, v)
	}
	l, err := auth.LocalFromEnv("ATUALIZA", os.Getenv, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"vi", "viewer"}, {"ed", "editor"}, {"ad", "admin"}} {
		if err := auth.RunCLI(l.Store, []string{"add", a[0], a[1], "--password-stdin"}, strings.NewReader("a good long password\n"), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := loadWebConfigFrom(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(nil)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	cfg.auth.BaseURL = ts.URL
	s, err := newServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rulesFile {
		seen := filesSeen{Path: "/conf/atualiza.yaml", Rules: []string{"ghcr.io/techarohq/anubis github TecharoHQ/anubis"}, Watch: []string{}, SeenAt: time.Now()}
		if err := s.st.putJSON(s.st.db, "files_seen", seen); err != nil {
			t.Fatal(err)
		}
	}
	ts.Config.Handler = s.routes()
	return ts, dir, l
}

func signedIn(t *testing.T, ts *httptest.Server, name string) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Transport: ts.Client().Transport, Jar: jar}
	_, body := post(t, c, ts.URL+"/login", url.Values{"name": {name}, "password": {"a good long password"}, "next": {"/"}})
	// administrators set up TOTP at the first sign-in, as a person would
	if m := regexp.MustCompile(`class="mono">([A-Z2-7 ]+)<`).FindStringSubmatch(body); m != nil {
		post(t, c, ts.URL+"/login/totp", url.Values{"code": {totp(t, strings.ReplaceAll(m[1], " ", ""), time.Now())}, "next": {"/"}})
	}
	return c
}

func post(t *testing.T, c *http.Client, u string, v url.Values) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMonitorsPage(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	// a fake GitHub for the test button
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"tag_name":"2026.10.4"},{"tag_name":"2026.10.2"},{"tag_name":"2026.12.0-rc1","prerelease":true}]`)
	}))
	defer gh.Close()
	testUpstream = func(u *Upstream) { u.GitHub, u.HTTP = gh.URL, gh.Client() }
	defer func() { testUpstream = nil }()

	img := url.Values{"type": {"image"}, "pattern": {"ghcr.io/goauthentik/server"}, "kind": {"github"}, "target": {"https://github.com/goauthentik/authentik"}, "note": {"SSO"}}

	vi := signedIn(t, ts, "vi")
	code, body := get(t, vi, ts.URL+"/monitors")
	if code != 200 || !strings.Contains(body, "TecharoHQ/anubis") || strings.Contains(body, `name="pattern"`) {
		t.Fatalf("viewer page: %d", code)
	}
	if code, _ := post(t, vi, ts.URL+"/monitors", img); code != 403 {
		t.Fatalf("viewer added a monitor: %d", code)
	}

	ed := signedIn(t, ts, "ed")
	// test: asks upstream, saves nothing
	img.Set("do", "test")
	code, body = post(t, ed, ts.URL+"/monitors", img)
	if code != 200 || !strings.Contains(body, "2026.10.4") || !strings.Contains(body, "ghcr.io/goauthentik/server   github   goauthentik/authentik") {
		t.Fatalf("test: %d %s", code, body)
	}
	if ms, _ := dbMonitors(t, dir); len(ms) != 0 {
		t.Fatal("the test saved something")
	}
	// save
	img.Set("do", "save")
	if code, body := post(t, ed, ts.URL+"/monitors", img); code != 200 || !strings.Contains(body, "Monitor added") {
		t.Fatalf("save: %d", code)
	}
	ms, _ := dbMonitors(t, dir)
	if len(ms) != 1 || ms[0].Target != "goauthentik/authentik" || ms[0].Author != "ed" || ms[0].Note != "SSO" {
		t.Fatalf("stored: %+v", ms)
	}
	if code, _ := post(t, ed, ts.URL+"/monitors", img); code != 409 {
		t.Fatal("duplicate accepted")
	}
	// an invalid one is refused with the form kept
	bad := url.Values{"type": {"project"}, "provider": {"gitlab"}, "repo": {"https://10.0.0.1/a/b"}, "name": {"x"}, "mode": {"fixed"}, "version": {"1.0"}, "do": {"save"}}
	if code, body := post(t, ed, ts.URL+"/monitors", bad); code != 400 || !strings.Contains(body, "https://10.0.0.1/a/b") {
		t.Fatalf("invalid: %d", code)
	}
	// pause, resume, remove
	id := ms[0].ID
	post(t, ed, ts.URL+"/monitors/"+id+"/pause", nil)
	if ms, _ := dbMonitors(t, dir); !ms[0].Paused {
		t.Fatal("not paused")
	}
	post(t, ed, ts.URL+"/monitors/"+id+"/resume", nil)
	if code, _ := post(t, vi, ts.URL+"/monitors/"+id+"/remove", nil); code != 403 {
		t.Fatal("viewer removed")
	}
	post(t, ed, ts.URL+"/monitors/"+id+"/remove", nil)
	if ms, _ := dbMonitors(t, dir); len(ms) != 0 {
		t.Fatal("not removed")
	}
	if code, _ := post(t, ed, ts.URL+"/monitors/nope/remove", nil); code != 404 {
		t.Fatal("unknown id")
	}
	a, _ := os.ReadFile(filepath.Join(dir, "access.jsonl"))
	for _, e := range []string{"monitor-add", "monitor-pause", "monitor-resume", "monitor-remove"} {
		if !strings.Contains(string(a), e) {
			t.Errorf("audit lacks %s", e)
		}
	}
	// pt page
	if _, body := get(t, ed, ts.URL+"/monitors?lang=pt"); !strings.Contains(body, "Software que uso") {
		t.Error("pt page")
	}
}

func TestRedactJSON(t *testing.T) {
	got := redactJSON("pmg   json:https://pmg.example.org/api/v?token=SECRET#data.version   gitlab   https://gitlab.com|pmg/pmg")
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "json:https://pmg.example.org/…#data.version") {
		t.Fatal(got)
	}
}

func TestWatchNoteHidesURL(t *testing.T) {
	ws := []Watch{{Name: "pmg", Current: "json:https://127.0.0.1:1/api?token=SECRET#v", Kind: "github", Target: "a/b"}}
	_, notes := watchItems(context.Background(), ws, &http.Client{Timeout: 2 * time.Second}, "t")
	if len(notes) != 1 || strings.Contains(notes[0], "SECRET") || strings.Contains(notes[0], "127.0.0.1:1/api") {
		t.Fatalf("%q", notes)
	}
}

// dbMonitors reads the web monitors the page stored.
func dbMonitors(t *testing.T, dir string) ([]Monitor, error) {
	t.Helper()
	st, err := openStore(dbPath(dir), true)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	return st.Monitors()
}

// A file monitor opens in the form, read-only; editors can use it as a model.
func TestFileMonitorView(t *testing.T) {
	ts, _, _ := monitorsServer(t)
	vi, ed := signedIn(t, ts, "vi"), signedIn(t, ts, "ed")
	code, body := get(t, vi, ts.URL+"/monitors?view=0")
	if code != 200 || !strings.Contains(body, `value="ghcr.io/techarohq/anubis"`) || !strings.Contains(body, `value="TecharoHQ/anubis"`) ||
		!strings.Contains(body, "fieldset class=\"plain\" disabled") || strings.Contains(body, "Use as a model") {
		t.Fatalf("viewer view: %d\n%s", code, body)
	}
	if _, body := get(t, ed, ts.URL+"/monitors?view=0"); !strings.Contains(body, "view=0&amp;model=1") {
		t.Fatal("editor: no model link")
	}
	code, body = get(t, ed, ts.URL+"/monitors?view=0&model=1")
	if code != 200 || !strings.Contains(body, `value="ghcr.io/techarohq/anubis"`) || strings.Contains(body, "fieldset class=\"plain\" disabled") || !strings.Contains(body, "Filled from a file monitor") {
		t.Fatalf("model: %d", code)
	}
	if code, _ := get(t, vi, ts.URL+"/monitors?view=9"); code != 404 {
		t.Fatalf("missing file monitor: %d", code)
	}
}

func TestLineForm(t *testing.T) {
	for _, c := range []struct {
		line, typ string
		want      monitorForm
	}{
		{"codeberg.org/forgejo/forgejo   gitea   https://codeberg.org|forgejo/forgejo", "image",
			monitorForm{Type: "image", Pattern: "codeberg.org/forgejo/forgejo", Kind: "gitea", Target: "https://codeberg.org/forgejo/forgejo", Mode: "fixed", Provider: "github"}},
		{"registry.x/images/elk   build   github   elk-zone/elk", "image",
			monitorForm{Type: "image", Pattern: "registry.x/images/elk", Kind: "build", Build: "github", Target: "elk-zone/elk", Mode: "fixed", Provider: "github"}},
		{"peertube   json:https://tube.example/api/v1/config#serverVersion   github   Chocobozzz/PeerTube", "project",
			monitorForm{Type: "project", Name: "peertube", Provider: "github", Repo: "Chocobozzz/PeerTube", Mode: "json", JSONURL: "https://tube.example/api/v1/config", JSONField: "serverVersion", Kind: "github"}},
		{"pmg   8.2.1   gitlab   https://git.example|pmg/pmg", "project",
			monitorForm{Type: "project", Name: "pmg", Provider: "gitlab", Repo: "https://git.example/pmg/pmg", Mode: "fixed", Version: "8.2.1", Kind: "github"}},
	} {
		got, ok := lineForm(c.line, c.typ)
		if !ok || got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.line, got, c.want)
		}
		// and the form makes the same line again
		if c.want.Kind != "custom" {
			v := url.Values{"type": {got.Type}, "pattern": {got.Pattern}, "kind": {got.Kind}, "build": {got.Build}, "target": {got.Target},
				"name": {got.Name}, "provider": {got.Provider}, "repo": {got.Repo}, "mode": {got.Mode}, "version": {got.Version}, "json_url": {got.JSONURL}, "json_field": {got.JSONField}}
			r, _ := http.NewRequest(http.MethodPost, "/", strings.NewReader(v.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			m, _, err := formMonitor(r)
			if err != nil || m.Line() != strings.Join(strings.Fields(c.line), "   ") {
				t.Errorf("round trip %q: %q %v", c.line, m.Line(), err)
			}
		}
	}
}

// Software I use: a Docker Hub image as the source, and "I updated" moves the version in
// use to the newer one the last round found.
func TestSoftwareIUpdated(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	ed := signedIn(t, ts, "ed")
	sw := url.Values{"type": {"project"}, "provider": {"hub"}, "repo": {"https://hub.docker.com/r/acme/tool"}, "name": {"tool"}, "mode": {"fixed"}, "version": {"1.2.0"}, "do": {"save"}}
	if code, body := post(t, ed, ts.URL+"/monitors", sw); code != 200 || !strings.Contains(body, "tool   1.2.0   hub   acme/tool") {
		t.Fatalf("save: %d", code)
	}
	ms, _ := dbMonitors(t, dir)
	id := ms[0].ID
	if code, _ := post(t, ed, ts.URL+"/monitors/"+id+"/updated", nil); code != 409 {
		t.Fatalf("no round yet: %d", code)
	}
	// a round found 1.3.0 for it
	st, _ := openStore(dbPath(dir), false)
	st.SaveReport(Report{At: time.Now(), Items: []Item{{Source: "web", Where: "tool", Image: "tool", Tag: "1.2.0", Verdict: Verdict{Status: StBehind, Latest: "1.3.0", Level: "minor"}}}})
	st.Close()
	if _, body := get(t, ed, ts.URL+"/monitors"); !strings.Contains(body, "I updated to 1.3.0") {
		t.Fatal("no I-updated button")
	}
	if code, body := post(t, ed, ts.URL+"/monitors/"+id+"/updated", nil); code != 200 || !strings.Contains(body, "tool   1.3.0   hub   acme/tool") {
		t.Fatalf("updated: %d", code)
	}
}
