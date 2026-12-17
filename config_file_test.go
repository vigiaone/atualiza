package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The example files and their YAML (config import) mean the same lists, in the same order.
func TestConfigImportMatchesTextFiles(t *testing.T) {
	y, err := importConfig("examples/rules", "examples/watch", "examples/targets")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseConfigFile("atualiza.yaml", []byte(y))
	if err != nil {
		t.Fatalf("%v\n%s", err, y)
	}
	want, err := loadTextFiles("examples/rules", "examples/watch", "examples/targets")
	if err != nil {
		t.Fatal(err)
	}
	if msg := sameFiles(want, got); msg != "" {
		t.Fatalf("%s differ:\nwant %+v\ngot  %+v", msg, want, got)
	}
	if len(got.Rules) == 0 || len(got.Watches) == 0 || len(got.Targets) == 0 || len(got.Skips) == 0 {
		t.Fatalf("an empty list: %s", got.summary())
	}
	if strings.Join(got.RuleLines, "\n") != strings.Join(want.RuleLines, "\n") || strings.Join(got.WatchLines, "\n") != strings.Join(want.WatchLines, "\n") {
		t.Fatalf("lines differ:\n%q\n%q", got.RuleLines, want.RuleLines)
	}
	// comments are kept: whole lines as YAML comments, end-of-line ones as notes
	if !strings.Contains(y, "# leave out of the round altogether") {
		t.Fatalf("comment lost:\n%s", y)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"rules": "nginx  hub  library/nginx   # the official one\n", "watch": "pmg 8.2.1 github proxmox/pmg-api # by hand\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	y, err = importConfig(filepath.Join(dir, "rules"), filepath.Join(dir, "watch"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(y, `note: the official one`) || !strings.Contains(y, `note: by hand`) || !strings.Contains(y, "targets: []") {
		t.Fatalf("notes or empty list:\n%s", y)
	}
	var out, errw bytes.Buffer
	if code := configCommand([]string{"import", "-rules", filepath.Join(dir, "rules"), "-watch", filepath.Join(dir, "watch")}, &out, &errw); code != 0 {
		t.Fatalf("config import: %d %s", code, errw.String())
	}
	p := filepath.Join(dir, "atualiza.yaml")
	if err := os.WriteFile(p, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := configCommand([]string{"check", p}, &out, &errw); code != 0 || !strings.Contains(out.String(), "1 rule, 1 watch entry") {
		t.Fatalf("config check: %d %q %q", code, out.String(), errw.String())
	}
}

func TestConfigFileRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"unknown key":       {"rules:\n  - pattern: nginx\n    kind: hub\n    taget: library/nginx\n", "taget"},
		"space":             {"rules:\n  - pattern: nginx\n    kind: hub\n    target: library nginx\n", "rules[0] (nginx): target has a space"},
		"hash":              {"rules:\n  - pattern: nginx\n    kind: hub\n    target: 'a#b'\n", "target has a #"},
		"bad kind":          {"rules:\n  - pattern: nginx\n    kind: nope\n", "rules[0] (nginx)"},
		"missing kind":      {"rules:\n  - pattern: nginx\n", "kind is required"},
		"duplicate watch":   {"watch:\n  - {name: a, current: '1', kind: github, target: o/a}\n  - {name: a, current: '2', kind: github, target: o/b}\n", "watch[1] (a): name already used by watch[0]"},
		"skip no target":    {"targets:\n  - {name: pve1, address: pve1.example.org}\nskip:\n  - where: pve2/ci\n", "skip[0] (pve2/ci)"},
		"skip twice":        {"targets:\n  - {name: pve1, address: x}\nskip:\n  - where: pve1/ci\n  - where: pve1/ci\n", "skip[1] (pve1/ci)"},
		"target named skip": {"targets:\n  - {name: skip, address: x}\n", "skip is not a target name"},
		"not a list":        {"rules: nginx\n", "atualiza.yaml"},
	} {
		_, err := ParseConfigFile("atualiza.yaml", []byte(tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// versions written without quotes stay as written (1.10 is not 1.1, 18 is not 18.0)
	f, err := ParseConfigFile("atualiza.yaml", []byte("watch:\n  - {name: a, current: 1.10, kind: github, target: o/a}\n  - name: b\n    current: 18\n    kind: github\n    target: o/b\n"))
	if err != nil || f.Watches[0].Current != "1.10" || f.Watches[1].Current != "18" {
		t.Fatalf("unquoted versions: %v %+v", err, f)
	}
	// json:<url>#<field> keeps its "#"
	f, err = ParseConfigFile("atualiza.yaml", []byte("watch:\n  - {name: pt, current: 'json:https://t.example/api#serverVersion', kind: github, target: Chocobozzz/PeerTube}\n"))
	if err != nil || len(f.Watches) != 1 {
		t.Fatalf("json current: %v %+v", err, f)
	}
}

func TestConfigEnvExclusive(t *testing.T) {
	t.Setenv("ATUALIZA_CONFIG", "/etc/atualiza/conf/atualiza.yaml")
	t.Setenv("ATUALIZA_RULES", "/etc/atualiza/rules")
	t.Setenv("ATUALIZA_SOURCES", "watch")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "unset ATUALIZA_RULES") {
		t.Fatalf("both set: %v", err)
	}
}

// The worker keeps the YAML it accepted: a broken file is refused (the lists in force stay),
// a restart on it starts on the last good copy, and a round never marks the file's rules as
// web ones (credentials still serve them).
func TestWorkerConfigReload(t *testing.T) {
	dir := testDir(t)
	p := filepath.Join(dir, "atualiza.yaml")
	good := "rules:\n  - {pattern: nginx, kind: hub, target: library/nginx}\nwatch:\n  - {name: pmg, current: 8.2.1, kind: github, target: proxmox/pmg-api}\n"
	if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &config{sources: map[string]bool{}, dataDir: dir, lang: "en", loc: time.UTC, configFile: p}
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	wk := &worker{cfg: c, st: st, now: func() time.Time { return now }}
	if err := wk.openConfig(); err != nil {
		t.Fatal(err)
	}
	if len(c.loaded.Rules) != 1 {
		t.Fatalf("loaded: %+v", c.loaded)
	}
	// the round merges web monitors into a copy: the loaded rules keep Web false
	if err := st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		return append(ms, Monitor{ID: "m1", Type: "image", Pattern: "redis", Kind: "hub", Target: "library/redis", Author: "ana", Created: now}), nil
	}); err != nil {
		t.Fatal(err)
	}
	ms, _ := st.Monitors()
	f, _ := c.files()
	for range 2 {
		rules, ws := roundLists(f, true, ms)
		if len(rules) != 2 || rules[0].Web || !rules[1].Web || len(ws) != 1 || ws[0].Web {
			t.Fatalf("merged: %+v %+v", rules, ws)
		}
	}
	if len(c.loaded.Rules) != 1 || c.loaded.Rules[0].Web {
		t.Fatalf("the loaded rules changed: %+v", c.loaded.Rules)
	}
	wk.publishFiles()
	seen, ok, _ := st.FilesSeen()
	if !ok || seen.Path != p || len(seen.Rules) != 1 || seen.Rules[0] != "nginx hub library/nginx" || seen.Error != "" {
		t.Fatalf("published: %+v", seen)
	}
	// broken: refused, the one in force stays, the page is told
	if err := os.WriteFile(p, []byte("rules:\n  - {pattern: nginx, kind: nope}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	wk.reload()
	wk.publishFiles()
	if f, _ := c.files(); len(f.Rules) != 1 || f.Rules[0].Kind != "hub" {
		t.Fatalf("after a bad file: %+v", f.Rules)
	}
	if seen, _, _ = st.FilesSeen(); seen.Error == "" || len(seen.Rules) != 1 {
		t.Fatalf("refusal not published: %+v", seen)
	}
	// a restart on the broken file starts on the last good copy
	c2 := &config{sources: map[string]bool{}, dataDir: dir, lang: "en", loc: time.UTC, configFile: p}
	wk2 := &worker{cfg: c2, st: st, now: wk.now}
	if err := wk2.openConfig(); err != nil {
		t.Fatalf("restart on a broken file: %v", err)
	}
	if len(c2.loaded.Rules) != 1 || c2.loaded.Rules[0].Target != "library/nginx" {
		t.Fatalf("last good: %+v", c2.loaded)
	}
	// a good change is taken
	if err := os.WriteFile(p, []byte(good+"  - {name: gitlab, current: '18.0', kind: gitlab, target: 'https://gitlab.com|gitlab-org/gitlab'}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wk2.reload()
	if len(c2.loaded.Watches) != 2 {
		t.Fatalf("reload: %+v", c2.loaded.Watches)
	}
	// the page reads what the worker published (no file mounted)
	wk2.publishFiles()
	srv := &server{cfg: webConfig{}, st: st}
	pf := srv.fileLists()
	if len(pf.RuleLines) != 1 || len(pf.WatchLines) != 2 || len(pf.Watches) != 2 {
		t.Fatalf("page lists: %+v", pf)
	}
	if svcs := srv.services(); !strings.Contains(strings.Join(svcs, " "), "gitlab@gitlab.com") {
		t.Fatalf("services: %v", svcs)
	}
}

// With ATUALIZA_CONFIG the page mounts no file: Monitors, Credentials and Sources show what the
// worker published, a refused file is on Sources, and the API's health degrades.
func TestPagesWithConfigFile(t *testing.T) {
	ts, dir, _ := monitorsServerWith(t, false)
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	loaded := time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC)
	errAt := loaded.Add(time.Hour)
	seen := filesSeen{Path: "/conf/atualiza.yaml", Digest: "abc123", LoadedAt: &loaded, SeenAt: errAt,
		Rules:   []string{"ghcr.io/techarohq/anubis github TecharoHQ/anubis"},
		Watch:   []string{"gitlab json:https://gitlab.example.org/api/v4/version#version gitlab https://git.self.example|gitlab-org/gitlab"},
		Targets: 2, Skips: 1}
	if err := st.putJSON(st.db, "files_seen", seen); err != nil {
		t.Fatal(err)
	}
	vi, ad := signedIn(t, ts, "vi"), signedIn(t, ts, "ad")
	if code, body := get(t, vi, ts.URL+"/monitors"); code != 200 || !strings.Contains(body, "TecharoHQ/anubis") || !strings.Contains(body, "gitlab-org/gitlab") {
		t.Fatalf("monitors: %d\n%s", code, body)
	}
	if code, body := get(t, ad, ts.URL+"/settings/credentials"); code != 200 || !strings.Contains(body, "git.self.example") {
		t.Fatalf("credentials: %d\n%s", code, body)
	}
	code, body := get(t, vi, ts.URL+"/settings/sources")
	if code != 200 || !strings.Contains(body, "/conf/atualiza.yaml") || !strings.Contains(body, "1 rules, 1 watch, 2 targets, 1 skips") || strings.Contains(body, "refused the latest") {
		t.Fatalf("sources: %d\n%s", code, body)
	}
	srv := &server{st: st}
	health := func() map[string]any {
		rec := httptest.NewRecorder()
		srv.apiHealth(rec, httptest.NewRequest("GET", "/api/v1/health", nil))
		var v map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v["checks"].(map[string]any)["config"].(map[string]any)
	}
	if c := health(); c["status"] != "ok" {
		t.Fatalf("health config: %v", c)
	}
	seen.Error, seen.ErrorAt = "atualiza.yaml: rules[0] (nginx): unknown kind \"nope\"", &errAt
	if err := st.putJSON(st.db, "files_seen", seen); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, vi, ts.URL+"/settings/sources"); !strings.Contains(body, "refused the latest") || !strings.Contains(body, "rules[0] (nginx)") {
		t.Fatalf("refusal not shown:\n%s", body)
	}
	if c := health(); c["status"] != "degraded" {
		t.Fatalf("health config after a refusal: %v", c)
	}
	st.Close()
}
