package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestProbeItems(t *testing.T) {
	out := strings.Join([]string{
		"-|kuma|louislam/uptime-kuma:2.5.7|kuma|/opt/kuma|kuma|Up 3 days",
		"ns1|dns-server|technitium/dns-server:15.6.2|dns|/opt/technitium|dns|Up 2 hours",
		"web|old|sha256:abcdef|x|/x|x|Up 1 day",
		"broken line",
		"##ct 140 (leaf): timeout",
		"",
	}, "\n")
	items, notes := probeItems("tango", out)
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	if items[0].Where != "tango" || items[0].Image != "louislam/uptime-kuma" || items[0].Tag != "2.5.7" || items[0].Compose != "/opt/kuma" {
		t.Errorf("host item: %+v", items[0])
	}
	if items[1].Where != "tango/ns1" || items[1].Container != "dns-server" {
		t.Errorf("guest item: %+v", items[1])
	}
	if len(notes) != 1 || notes[0] != "tango: ct 140 (leaf): timeout" {
		t.Errorf("notes: %q", notes)
	}
}

func TestParseTargets(t *testing.T) {
	ts, err := parseTargets(strings.NewReader("# x\nsierra sierra.example.org:44400\nmail 203.0.113.5 admin\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Target{{"sierra", "sierra.example.org:44400", "root"}, {"mail", "203.0.113.5:22", "admin"}}
	if fmt.Sprint(ts) != fmt.Sprint(want) {
		t.Errorf("targets: %+v", ts)
	}
	if _, err := parseTargets(strings.NewReader("only-a-name\n")); err == nil {
		t.Error("a line without an address should fail")
	}
}

// archive builds a GitLab-like repository archive with the given files under apps/.
func archive(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		full := "k8s-config-main-abc123/apps/" + name
		if err := tw.WriteHeader(&tar.Header{Name: full, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.WriteHeader(&tar.Header{Name: "k8s-config-main-abc123/README.md", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
	tw.Write([]byte("hi"))
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

var testManifests = map[string]string{
	"nextcloud/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  namespace: gcn
spec:
  template:
    spec:
      containers:
      - image: nextcloud:31.0.8-apache
        env:
        - name: POSTGRES_HOST
      - image: "redis:7.4"
      - image: nextcloud:31.0.8-apache
`,
	"nextcloud/pvc.yaml":     "kind: PersistentVolumeClaim\n",
	"nextcloud/ci.yml":       "image: should-not-count:1\n",
	"static/deployment.yaml": "metadata:\n  namespace: web\nspec:\n  containers:\n  - image: ghcr.io/acme/site:v1.2.0\n",
	"nodeploy/service.yaml":  "kind: Service\n",
	"deep/sub/x.yaml":        "image: nope:1\n",
}

func TestK8sItems(t *testing.T) {
	files, err := readManifests(bytes.NewReader(archive(t, testManifests)), "apps")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["deep/sub/x.yaml"]; ok {
		t.Error("nested files are not app manifests")
	}
	items := k8sItems(files)
	got := []string{}
	for _, it := range items {
		got = append(got, fmt.Sprintf("%s %s %s:%s data=%s infra=%v", it.Where, it.Namespace, it.Image, it.Tag, it.Data, it.Infra))
	}
	want := []string{
		"nextcloud gcn nextcloud:31.0.8-apache data=db,pvc infra=false",
		"nextcloud gcn redis:7.4 data=db,pvc infra=true",
		"static web ghcr.io/acme/site:v1.2.0 data= infra=false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestStateNewsAndPrune(t *testing.T) {
	items := []Item{
		{Source: "k8s", Where: "nextcloud", Image: "nextcloud", Tag: "31.0.8", Data: "db", Verdict: Verdict{Status: StBehind, Latest: "32.0.1", Level: "major"}},
		{Source: "ssh", Where: "tango/kuma", Image: "nextcloud", Tag: "31.0.8", Verdict: Verdict{Status: StBehind, Latest: "32.0.1", Level: "major"}},
		{Source: "ssh", Where: "zulu", Image: "traefik", Tag: "3.1.0", Verdict: Verdict{Status: StBehind, Latest: "3.1.2", Level: "patch"}},
		{Source: "ssh", Where: "zulu", Image: "ok", Tag: "1.0.0", Verdict: Verdict{Status: StOK, Latest: "1.0.0"}},
		{Source: "ssh", Where: "zulu", Image: "pg", Tag: "17", Verdict: Verdict{Status: StFloating, Latest: "18.1", Level: "major", Pin: "17.6"}},
	}
	ups := group(items)
	if len(ups) != 3 || ups[0].Image != "nextcloud" || ups[2].Image != "traefik" {
		t.Fatalf("group: %+v", ups)
	}
	if !ups[0].Data || strings.Join(ups[0].Where, ",") != "k8s:nextcloud,tango/kuma" {
		t.Errorf("merged update: %+v", ups[0])
	}
	s := &State{Notified: map[string]string{"traefik:3.1.0": "3.1.2", "gone:1": "2"}}
	news := s.news(ups)
	if len(news) != 2 {
		t.Fatalf("news: %+v", news)
	}
	s.mark(ups)
	if len(s.news(ups)) != 0 {
		t.Error("announced updates came back as news")
	}
	s.prune(items, time.Now())
	if _, ok := s.Notified["gone:1"]; ok {
		t.Error("prune kept an image that no longer runs")
	}
	// upstream moves again: news again
	ups[2].Latest = "3.1.3"
	if n := s.news(ups); len(n) != 1 || n[0].Image != "traefik" {
		t.Errorf("a newer upstream should be news: %+v", n)
	}
}

func TestReportDue(t *testing.T) {
	mon9 := time.Date(2026, 11, 9, 9, 5, 0, 0, time.UTC)
	s := &State{}
	switch {
	case !s.reportDue(mon9, -1, 9, false):
		t.Error("daily report at 9:05")
	case s.reportDue(mon9.Add(-time.Hour), -1, 9, false):
		t.Error("report before its hour")
	case s.reportDue(mon9, -1, 9, true):
		t.Error("report off")
	case !s.reportDue(mon9, int(time.Monday), 9, false) || s.reportDue(mon9.AddDate(0, 0, 1), int(time.Monday), 9, false):
		t.Error("weekly report day")
	}
	s.LastReport = "2026-11-09"
	if s.reportDue(mon9.Add(5*time.Hour), -1, 9, false) {
		t.Error("report sent twice the same day")
	}
	if !s.reportDue(mon9.AddDate(0, 0, 1), -1, 9, false) {
		t.Error("next day's report")
	}
	// the round after the hour still catches up (Mac/host was down at 9:00)
	if !(&State{}).reportDue(mon9.Add(8*time.Hour), -1, 9, false) {
		t.Error("late round should send the day's report")
	}
}

func TestMessagesSplit(t *testing.T) {
	var ups []Update
	for i := 0; i < 30; i++ {
		ups = append(ups, Update{Image: fmt.Sprintf("example/app-%02d", i), Tag: "1.0.0", Latest: "1.1.0", Level: "minor", Where: []string{fmt.Sprintf("k8s:app-%02d", i)}})
	}
	ups[0].Status, ups[0].Pin, ups[0].Level = StFloating, "1.0.9", "pin"
	ups[1].Data = true
	ups[2].Image = strings.Repeat("x", 900)
	parts := messages("header", ups, []string{"footer"}, "@guto @ana@x.social", 500, tr("pt"))
	if len(parts) < 3 {
		t.Fatalf("expected several posts, got %d", len(parts))
	}
	all := strings.Join(parts, "\n")
	for i, p := range parts {
		if utf8.RuneCountInString(p) > 500 {
			t.Errorf("part %d has %d chars", i, utf8.RuneCountInString(p))
		}
		if !strings.HasPrefix(p, "@guto @ana@x.social\n\n") || !strings.HasSuffix(p, fmt.Sprintf("(%d/%d)", i+1, len(parts))) {
			t.Errorf("part %d: mentions/marker: %q", i, p)
		}
	}
	for _, want := range []string{"• example/app-00 1.0.0 → 1.1.0 (tag móvel, fixar 1.0.9)", "(minor, stateful)", "example/app-29", "footer", "…"} {
		if !strings.Contains(all, want) {
			t.Errorf("messages lack %q", want)
		}
	}
	if one := messages("h", ups[3:4], nil, "@g", 500, tr("en")); len(one) != 1 || strings.Contains(one[0], "(1/1)") {
		t.Errorf("one post needs no marker: %q", one)
	}
	if mentionsOf(" gutocarvalho, @ana@x.social ") != "@gutocarvalho @ana@x.social" {
		t.Error("mentionsOf")
	}
}

// fakeWorld: GitLab archive + Docker Hub + GitHub + Mastodon in one test server.
type fakeWorld struct {
	t     *testing.T
	mu    sync.Mutex
	posts []url.Values
	srv   *httptest.Server
}

func newWorld(t *testing.T) *fakeWorld {
	w := &fakeWorld{t: t}
	arc := archive(t, testManifests)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/group%2Fk8s-config/repository/archive.tar.gz", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("path") != "apps" || r.URL.Query().Get("sha") != "main" {
			rw.WriteHeader(400)
			return
		}
		rw.Write(arc)
	})
	mux.HandleFunc("GET /v2/repositories/library/nextcloud/tags/", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			json.NewEncoder(rw).Encode(map[string]any{"results": []map[string]string{{"name": "31.0.9-apache"}}})
			return
		}
		next := "http://" + r.Host + "/v2/repositories/library/nextcloud/tags/?page=2"
		json.NewEncoder(rw).Encode(map[string]any{"next": next, "results": []map[string]string{{"name": "32.0.1-apache"}, {"name": "33.0.0rc1-apache"}, {"name": "latest"}}})
	})
	mux.HandleFunc("GET /repos/acme/site/releases", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode([]map[string]any{{"tag_name": "v1.3.0-beta", "prerelease": true}, {"tag_name": "v1.2.1"}})
	})
	mux.HandleFunc("GET /api/v2/instance", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(map[string]any{"configuration": map[string]any{"statuses": map[string]any{"max_characters": 5000}}})
	})
	mux.HandleFunc("POST /api/v1/statuses", func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			rw.WriteHeader(401)
			return
		}
		form := url.Values{}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") { // goweb's transport
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			for k, v := range m {
				form.Set(k, v)
			}
		} else {
			r.ParseForm()
			form = r.PostForm
		}
		w.mu.Lock()
		w.posts = append(w.posts, form)
		n := len(w.posts)
		w.mu.Unlock()
		json.NewEncoder(rw).Encode(map[string]string{"id": fmt.Sprint(n)})
	})
	w.srv = httptest.NewServer(mux)
	t.Cleanup(w.srv.Close)
	return w
}

func TestRunEndToEnd(t *testing.T) {
	w := newWorld(t)
	dir := testDir(t)
	c := &config{
		sources: map[string]bool{"k8s": true}, dataDir: dir, lang: "en", loc: time.UTC, noReport: true, cacheTTL: 6 * time.Hour,
		k8sGitLab: w.srv.URL, k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps",
		mastoURL: w.srv.URL, mastoToken: "bot-token", notifyTo: "guto",
	}
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	ctx := context.Background()

	// dry run: nothing sent, nothing kept
	if err := round(t, ctx, c, true, false); err != nil {
		t.Fatal(err)
	}
	if len(w.posts) != 0 {
		t.Fatal("dry run sent a message")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err == nil {
		t.Fatal("dry run wrote the state")
	}

	if err := round(t, ctx, c, false, false); err != nil {
		t.Fatal(err)
	}
	if len(w.posts) != 1 {
		t.Fatalf("posts: %d", len(w.posts))
	}
	p := w.posts[0]
	msg := p.Get("status")
	if p.Get("visibility") != "direct" || !strings.HasPrefix(msg, "@guto\n\n2 new versions") {
		t.Errorf("post: %v", p)
	}
	for _, want := range []string{"nextcloud 31.0.8-apache → 32.0.1-apache (major, stateful)", "k8s:nextcloud", "ghcr.io/acme/site v1.2.0 → v1.2.1 (patch)"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "redis") {
		t.Error("infra image announced without ATUALIZA_INFRA")
	}
	var rep Report
	b, _ := os.ReadFile(filepath.Join(dir, "report.json"))
	if err := json.Unmarshal(b, &rep); err != nil || len(rep.Items) != 2 {
		t.Errorf("report: %v %+v", err, rep)
	}

	// next round, nothing new: silence
	if err := round(t, ctx, c, false, false); err != nil {
		t.Fatal(err)
	}
	if len(w.posts) != 1 {
		t.Errorf("a round with no news sent %d more posts", len(w.posts)-1)
	}
	// forced report: everything behind, the two announced since the last report marked new
	if err := round(t, ctx, c, false, true); err != nil {
		t.Fatal(err)
	}
	rep2 := w.posts[len(w.posts)-1].Get("status")
	if len(w.posts) != 2 || !strings.Contains(rep2, "Report: 2 new since the last one, 2 images behind in all.") || strings.Count(rep2, "🆕") != 2 {
		t.Errorf("report: %s", rep2)
	}
	// next report: nothing announced in between, nothing marked new
	if err := round(t, ctx, c, false, true); err != nil {
		t.Fatal(err)
	}
	rep3 := w.posts[len(w.posts)-1].Get("status")
	if !strings.Contains(rep3, "Report: 0 new since the last one, 2 images behind in all.") || strings.Contains(rep3, "🆕") {
		t.Errorf("second report: %s", rep3)
	}
	// the upstream cache kept the tags: a round with the hub gone still works
	if _, err := os.Stat(filepath.Join(dir, "upstream.json")); err != nil {
		t.Errorf("upstream cache not written: %v", err)
	}
}

func TestLoadConfig(t *testing.T) {
	for k, v := range map[string]string{"ATUALIZA_SOURCES": "k8s", "ATUALIZA_K8S_GITLAB": "https://g", "ATUALIZA_K8S_PROJECT": "a/b", "ATUALIZA_REPORT": "friday 8", "ATUALIZA_LANG": "pt"} {
		t.Setenv(k, v)
	}
	c, err := loadConfigFrom(os.Getenv)
	if err != nil || c.reportDay != int(time.Friday) || c.reportHour != 8 || c.lang != "pt" || c.cacheTTL != 6*time.Hour {
		t.Fatalf("%v %+v", err, c)
	}
	for k, v := range map[string]string{"ATUALIZA_SOURCES": "k8s nope", "ATUALIZA_REPORT": "someday 9", "ATUALIZA_LANG": "xx", "ATUALIZA_UPSTREAM_TTL": "soon"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := loadConfigFrom(os.Getenv); err == nil {
				t.Errorf("%s=%s should fail", k, v)
			}
		})
	}
	t.Setenv("ATUALIZA_SOURCES", "ssh")
	if _, err := loadConfigFrom(os.Getenv); err == nil {
		t.Error("ssh without key/targets should fail")
	}
}

func TestParseWatch(t *testing.T) {
	ws, err := parseWatch(strings.NewReader(`# comment
peertube  json:https://tube.example/api/v1/config#serverVersion  github  Chocobozzz/PeerTube  # trailing
pmg       8.2.1   gitlab  https://git.example|pmg/pmg
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 || ws[0].Current != "json:https://tube.example/api/v1/config#serverVersion" || ws[1].Target != "https://git.example|pmg/pmg" {
		t.Errorf("watch: %+v", ws)
	}
	for _, bad := range []string{"a 1 github", "a 1 nope x", "a json:https://x github o/r", "a 1 gitlab no-base"} {
		if _, err := parseWatch(strings.NewReader(bad)); err == nil {
			t.Errorf("watch %q: want an error", bad)
		}
	}
}

func TestWatchAndIgnore(t *testing.T) {
	w := newWorld(t)
	extra := http.NewServeMux()
	extra.HandleFunc("GET /api/v1/config", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(map[string]any{"serverVersion": "8.3.1", "nested": map[string]any{"v": "4.7.5+ours"}})
	})
	extra.HandleFunc("GET /repos/Chocobozzz/PeerTube/releases", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode([]map[string]any{{"tag_name": "v8.4.0"}, {"tag_name": "v8.3.1"}})
	})
	extra.HandleFunc("GET /repos/mastodon/mastodon/releases", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode([]map[string]any{{"tag_name": "v4.7.5"}})
	})
	es := httptest.NewServer(extra)
	defer es.Close()
	dir := testDir(t)
	wf := filepath.Join(dir, "watch")
	os.WriteFile(wf, []byte(fmt.Sprintf("peertube json:%s/api/v1/config#serverVersion github Chocobozzz/PeerTube\nmastodon json:%s/api/v1/config#nested.v github mastodon/mastodon\nbroken json:%s/nope#x github a/b\n", es.URL, es.URL, es.URL)), 0o600)
	rf := filepath.Join(dir, "rules")
	os.WriteFile(rf, []byte("ghcr.io/acme/* ignore\n"), 0o600)
	lists, err := loadTextFiles(rf, wf, "")
	if err != nil {
		t.Fatal(err)
	}
	c := &config{
		sources: map[string]bool{"k8s": true, "watch": true}, dataDir: dir, lang: "en", loc: time.UTC, noReport: true,
		k8sGitLab: w.srv.URL, k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps", loaded: lists,
		mastoURL: w.srv.URL, mastoToken: "bot-token", notifyTo: "guto",
	}
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, es.URL }
	defer func() { upstreamBases = nil }()
	// GitHub goes to the extra server; the hub stays on the world server
	if err := round(t, context.Background(), c, false, false); err != nil {
		t.Fatal(err)
	}
	if len(w.posts) != 1 {
		t.Fatalf("posts: %d", len(w.posts))
	}
	msg := w.posts[0].Get("status")
	if !strings.Contains(msg, "• peertube 8.3.1 → v8.4.0 (minor)") {
		t.Errorf("watch entry missing:\n%s", msg)
	}
	if strings.Contains(msg, "acme") || strings.Contains(msg, "mastodon") {
		t.Errorf("ignored image or up-to-date watch entry announced:\n%s", msg)
	}
	var rep Report
	b, _ := os.ReadFile(filepath.Join(dir, "report.json"))
	json.Unmarshal(b, &rep)
	found := false
	for _, it := range rep.Items {
		if it.Where == "mastodon" && it.Verdict.Status == StOK {
			found = true
		}
	}
	if !found {
		t.Errorf("4.7.5+ours should be OK against v4.7.5: %+v", rep.Items)
	}
	if !strings.Contains(strings.Join(rep.Notes, ";"), "watch broken:") {
		t.Errorf("notes: %q", rep.Notes)
	}
}

// The files in examples/ are what the README tells people to copy: they must parse.
func TestExamplesParse(t *testing.T) {
	for name, parse := range map[string]func(*os.File) error{
		"rules":   func(f *os.File) error { _, err := parseRules(f); return err },
		"watch":   func(f *os.File) error { _, err := parseWatch(f); return err },
		"targets": func(f *os.File) error { _, err := parseTargets(f); return err },
	} {
		f, err := os.Open(filepath.Join("examples", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := parse(f); err != nil {
			t.Errorf("examples/%s: %v", name, err)
		}
		f.Close()
	}
}

// Text from outside (upstream tags, image names, hosts) must never mention anyone.
func TestNoInjectedMentions(t *testing.T) {
	if got := validTags([]string{"v1.2.3", "1.0.0+build.1", "v2 @evil@x.social", "@evil", "", strings.Repeat("9", 200), "ok_1-2"}); strings.Join(got, ",") != "v1.2.3,1.0.0+build.1,ok_1-2" {
		t.Errorf("validTags: %q", got)
	}
	u := Update{Image: "ghcr.io/x/y", Tag: "1", Latest: "2", Where: []string{"host@evil.example/guest"}}
	line := updateLine(u, tr("en"))
	if strings.Contains(line, "@evil") || !strings.Contains(line, "@​evil") {
		t.Errorf("updateLine: %q", line)
	}
	parts := messages("h", []Update{u}, []string{"note from @someone"}, "@guto", 500, tr("en"))
	if strings.Count(parts[0], "@g") != 1 || strings.Contains(parts[0], "@someone") {
		t.Errorf("only the configured recipients may be mentioned: %q", parts[0])
	}
}

func TestUpstreamCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(rw).Encode(map[string]any{"results": []map[string]string{{"name": "2.0.0"}}})
	}))
	defer srv.Close()
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	mk := func(cached map[string]CachedTags) *Upstream {
		return &Upstream{HTTP: srv.Client(), Hub: srv.URL, TTL: 6 * time.Hour, Cached: cached, now: func() time.Time { return now }}
	}
	fresh := map[string]CachedTags{"hub x/y": {At: now.Add(-time.Hour), Tags: []string{"1.5.0"}}}
	if tags, _ := mk(fresh).Tags(context.Background(), "hub", "x/y"); calls != 0 || tags[0] != "1.5.0" {
		t.Errorf("fresh cache not used: calls=%d tags=%v", calls, tags)
	}
	stale := map[string]CachedTags{"hub x/y": {At: now.Add(-7 * time.Hour), Tags: []string{"1.5.0"}}}
	u := mk(stale)
	if tags, _ := u.Tags(context.Background(), "hub", "x/y"); calls != 1 || tags[0] != "2.0.0" || !u.Cached["hub x/y"].At.Equal(now) {
		t.Errorf("stale cache not refreshed: calls=%d tags=%v", calls, tags)
	}
	// upstream failing: stale tags still answer
	down := &Upstream{HTTP: srv.Client(), Hub: "http://127.0.0.1:1", TTL: 6 * time.Hour, now: func() time.Time { return now },
		Cached: map[string]CachedTags{"hub x/y": {At: now.Add(-30 * time.Hour), Tags: []string{"1.4.0"}}}}
	if tags, err := down.Tags(context.Background(), "hub", "x/y"); err != nil || tags[0] != "1.4.0" {
		t.Errorf("stale fallback: %v %v", tags, err)
	}
}

func TestCollapse(t *testing.T) {
	var ups []Update
	for _, n := range []string{"web", "jvb", "prosody"} {
		ups = append(ups, Update{Image: "ghcr.io/jitsi/" + n, Tag: "stable-1-2", Latest: "stable-1-3", Status: StBehind, Level: "patch", Where: []string{"zulu/video"}})
	}
	ups = append(ups, Update{Image: "ghcr.io/jitsi/jibri", Tag: "stable-1-2", Latest: "stable-1-3", Status: StBehind, Level: "patch", Where: []string{"tango/other"}})
	ups = append(ups, Update{Image: "nginx", Tag: "1", Latest: "2", Level: "major", Where: []string{"a"}}, Update{Image: "redis", Tag: "1", Latest: "2", Level: "major", Where: []string{"a"}})
	got := collapse(ups)
	if len(got) != 4 || strings.Join(got[0].Group, ",") != "web,jvb,prosody" || len(got[1].Group) != 1 {
		t.Fatalf("collapse: %+v", got)
	}
	line := updateLine(got[0], tr("en"))
	if !strings.HasPrefix(line, "• ghcr.io/jitsi/{web, jvb, prosody} stable-1-2 → stable-1-3 (patch)") {
		t.Errorf("line: %q", line)
	}
}

// round runs one round the way the command line does (store opened for it).
func round(t *testing.T, ctx context.Context, c *config, dry, report bool) error {
	t.Helper()
	st, err := storeFor(c, dry)
	if err != nil {
		return err
	}
	defer st.Close()
	_, err = run(ctx, c, st, roundOpts{dry: dry, forceReport: report, autoReport: true})
	return err
}

// The k8s source's token never reaches a plaintext hop: Go keeps Authorization on a redirect
// to the same host name whatever the scheme or port, so https://host -> http://host would
// send it in the clear. fetch refuses the hop before it is made.
func TestK8sTokenNotSentOnRedirectDowngrade(t *testing.T) {
	var mu sync.Mutex
	var got string
	hit := false
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hit, got = true, r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer tlsSrv.Close()
	hc := tlsSrv.Client()
	hc.Timeout = 5 * time.Second
	k := &K8sRepo{HTTP: hc, GitLab: tlsSrv.URL, Project: "g/p", Ref: "main", Path: "apps", Token: "SECRET", UA: "t"}
	if _, err := k.fetch(context.Background()); err == nil {
		t.Fatal("fetch followed a redirect to plain http")
	}
	mu.Lock()
	defer mu.Unlock()
	if hit || got != "" {
		t.Fatalf("plaintext hop reached (Authorization %q)", got)
	}
}

func TestK8sRedirectPolicy(t *testing.T) {
	start, _ := http.NewRequest(http.MethodGet, "https://gitlab.example.org/api/v4/x", nil)
	for _, c := range []struct {
		to string
		ok bool
	}{
		{"https://gitlab.example.org/other", true},
		{"http://gitlab.example.org/other", false},
		{"https://gitlab.example.org:8443/other", false},
		{"https://evil.gitlab.example.org/other", false},
		{"https://elsewhere.example.org/other", false},
	} {
		next, _ := http.NewRequest(http.MethodGet, c.to, nil)
		if err := k8sRedirect(next, []*http.Request{start}); (err == nil) != c.ok {
			t.Errorf("%s: allowed=%v, want %v", c.to, err == nil, c.ok)
		}
	}
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = start
	}
	next, _ := http.NewRequest(http.MethodGet, "https://gitlab.example.org/again", nil)
	if k8sRedirect(next, via) == nil {
		t.Error("an endless redirect loop is followed")
	}
}
