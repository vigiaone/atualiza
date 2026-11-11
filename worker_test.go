package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/gcn/goweb/jobs"
)

func worldConfig(w *fakeWorld, dir string) *config {
	return &config{
		sources: map[string]bool{"k8s": true}, dataDir: dir, lang: "en", loc: time.UTC, reportHour: 9, reportDay: -1, cacheTTL: 6 * time.Hour,
		k8sGitLab: w.srv.URL, k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps",
		mastoURL: w.srv.URL, mastoToken: "bot-token", notifyTo: "guto",
	}
}

// The worker's first tick: the default schedule is written, the due round runs (news sent),
// and today's report, whose hour has passed, is marked done instead of sent (cron may have).
func TestWorkerFirstTick(t *testing.T) {
	w := newWorld(t)
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	dir := t.TempDir()
	c := worldConfig(w, dir)
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 11, 14, 0, 0, 0, time.UTC)
	wk := &worker{cfg: c, st: st, now: func() time.Time { return now }}
	if code := wk.tick(context.Background()); code != 0 {
		t.Fatalf("tick: %d", code)
	}
	sc, ok, _ := st.Schedule()
	if !ok || sc.EveryHours != 1 || sc.Minute != 47 || !sc.Daily || sc.DailyHour != 9 || sc.TZ != "UTC" {
		t.Fatalf("default schedule: %+v", sc)
	}
	if len(w.posts) != 1 || !strings.Contains(w.posts[0].Get("status"), "2 new versions") {
		t.Fatalf("posts: %v", w.posts)
	}
	js, _ := st.Jobs(5)
	kinds := map[string]string{}
	for _, j := range js {
		kinds[j.Kind] = j.State + ":" + j.Result
	}
	if !strings.HasPrefix(kinds["round"], "done:2 images, 2 behind, 2 new") || !strings.HasPrefix(kinds["report"], "done:skipped") {
		t.Fatalf("jobs: %v", kinds)
	}
	// the same slot again: nothing (the round already covered it)
	if wk.tick(context.Background()); len(w.posts) != 1 {
		t.Fatal("the slot ran twice")
	}
	// "check now" from the page
	if err := st.Enqueue("round", jobs.ManualKey("round"), "ana", now, now); err != nil {
		t.Fatal(err)
	}
	wk.tick(context.Background())
	js, _ = st.Jobs(1)
	if js[0].CreatedBy != "ana" || js[0].State != "done" {
		t.Fatalf("manual round: %+v", js[0])
	}
	if last, _ := st.LastRound(); last.IsZero() {
		t.Fatalf("last round %v", last)
	}
}

// Alerts held: the news are neither sent nor marked, and go out once the hold ends.
func TestHeldAlerts(t *testing.T) {
	w := newWorld(t)
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	c := worldConfig(w, t.TempDir())
	c.noReport = true
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	res, err := run(context.Background(), c, st, roundOpts{mute: true})
	if err != nil || len(w.posts) != 0 || !strings.Contains(res, "2 held") {
		t.Fatalf("held round: %q %v posts=%d", res, err, len(w.posts))
	}
	if s, _ := st.State(); len(s.Notified) != 0 {
		t.Fatalf("held news were marked: %v", s.Notified)
	}
	if _, err := run(context.Background(), c, st, roundOpts{}); err != nil || len(w.posts) != 1 {
		t.Fatalf("after the hold: %v posts=%d", err, len(w.posts))
	}
}

// The 0.4 files come into the database once, and answer as they did.
func TestImportFiles(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 11, 11, 9, 47, 0, 0, time.UTC)
	st0 := State{Notified: map[string]string{"nextcloud:31": "32"}, LastReport: "2026-11-11", LastReportAt: at,
		Log: []Announced{{At: at.Add(-time.Hour), Key: "nextcloud:31", Latest: "32"}}}
	writeJSON(filepath.Join(dir, "state.json"), st0)
	writeJSON(filepath.Join(dir, "report.json"), Report{At: at, Version: "0.4.2", Items: []Item{{Source: "k8s", Image: "nextcloud", Tag: "31"}}})
	writeJSON(filepath.Join(dir, "monitors.json"), []Monitor{{ID: "a1", Type: "image", Pattern: "ghcr.io/x/y", Kind: "github", Target: "x/y", Author: "ed", Created: at}})
	c := &config{dataDir: dir, monitorsFile: filepath.Join(dir, "monitors.json"), loc: time.UTC}
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, _ := st.State()
	if s.Notified["nextcloud:31"] != "32" || s.LastReport != "2026-11-11" || !s.since(at.Add(-2 * time.Hour))["nextcloud:31"] {
		t.Fatalf("state: %+v", s)
	}
	if last, _ := st.LastRound(); !last.Equal(at) {
		t.Fatalf("last round: %v", last)
	}
	if ms, _ := st.Monitors(); len(ms) != 1 || ms[0].Line() != "ghcr.io/x/y   github   x/y" {
		t.Fatalf("monitors: %+v", ms)
	}
	// once: a second start does not import again over what changed since
	s.Notified["nextcloud:31"] = "33"
	st.SaveState(s)
	if did, err := st.importFiles(dir, c.monitorsFile); err != nil || did != "" {
		t.Fatalf("second import: %q %v", did, err)
	}
	if s, _ := st.State(); s.Notified["nextcloud:31"] != "33" {
		t.Fatal("imported twice")
	}
}
