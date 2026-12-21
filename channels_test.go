package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

func channelWorker(t *testing.T, w *fakeWorld) (*worker, *config) {
	t.Helper()
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	t.Cleanup(func() { upstreamBases = nil })
	notify.Sleep = func(time.Duration) {}
	c := worldConfig(w, testDir(t))
	c.noReport, c.maxChars = true, 200
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	priv, _ := seal.NewPrivate()
	key, _ := seal.ParsePrivate(priv)
	return &worker{cfg: c, st: st, key: key, now: time.Now}, c
}

// The environment's account imported as a channel posts exactly what it posted before
// (the golden file of the legacy path).
func TestChannelPostsMatchLegacy(t *testing.T) {
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	ctx := context.Background()
	if res, ok := wk.importChannels(ctx, "ad"); !ok {
		t.Fatal(res)
	}
	chans, _ := wk.st.Channels()
	if len(chans) != 1 || chans[0].Settings["max_chars"] != "200" || chans[0].Settings["mention"] != "guto" || chans[0].Sealed["token"] == "" || chans[0].Settings["token"] != "" {
		t.Fatalf("imported: %+v", chans)
	}
	if res, ok := wk.round(false)(ctx, nil, defaultSchedule(wk.cfg)); !ok {
		t.Fatal(res)
	}
	if res, ok := wk.round(true)(ctx, nil, defaultSchedule(wk.cfg)); !ok {
		t.Fatal(res)
	}
	checkGolden(t, "testdata/mastodon-posts.golden", postsDump(w))
	ds, _ := wk.st.Deliveries(5)
	if len(ds) != 2 || !ds[0].OK || ds[0].What != "report" || ds[1].What != "news · 2" {
		t.Fatalf("deliveries: %+v", ds)
	}
}

// Channels exist but none takes the news: they are held (not sent, not marked).
func TestNoNewsChannelHolds(t *testing.T) {
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	ctx := context.Background()
	wk.importChannels(ctx, "ad")
	chans, _ := wk.st.Channels()
	c := chans[0]
	c.Receives = []string{"report"}
	wk.st.UpdateChannel(c, "ad", time.Now())
	res, ok := wk.round(false)(ctx, nil, defaultSchedule(wk.cfg))
	if !ok || len(w.posts) != 0 || !strings.Contains(res, "held") {
		t.Fatalf("round: %q posts=%d", res, len(w.posts))
	}
	if s, _ := wk.st.State(); len(s.Notified) != 0 {
		t.Fatal("held news were marked")
	}
}

// A channel whose stored settings no longer pass the checks is not used, and says why.
func TestChannelSettingsCheckedAgain(t *testing.T) {
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	ctx := context.Background()
	wk.importChannels(ctx, "ad")
	chans, _ := wk.st.Channels()
	c := chans[0]
	c.Settings["visibility"] = "everyone" // not an option
	wk.st.UpdateChannel(c, "ad", time.Now())
	if res, ok := wk.testChannel(ctx, "1", "ad"); ok || !strings.Contains(res, "checks") {
		t.Fatalf("test: %q", res)
	}
}

// Mattermost gets the same lines, with outside text unable to make links.
func TestMattermostChannel(t *testing.T) {
	var got []string
	mm := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		b.Write(buf[:n])
		got = append(got, b.String())
		rw.Write([]byte("ok"))
	}))
	defer mm.Close()
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	kind, _ := notify.KindByName("mattermost")
	hook := mm.URL + "/hooks/SECRET"
	sealed, _ := seal.SealBound(wk.key.PublicHex(), hook, kind.Binding("webhook_url", notify.Values{}))
	wk.st.CreateChannel(notify.Channel{Kind: "mattermost", Name: "mm", Enabled: true, Settings: map[string]string{"username": "atualiza"},
		Sealed: map[string]string{"webhook_url": sealed}, Receives: []string{"news", "failures"}}, "ad", time.Now())
	ctx := context.Background()
	if res, ok := wk.round(false)(ctx, nil, defaultSchedule(wk.cfg)); !ok {
		t.Fatal(res)
	}
	if len(got) != 1 || !strings.Contains(got[0], `2 new versions to update to:`) || !strings.Contains(got[0], `ghcr.io/acme/site`) || strings.Contains(got[0], "@guto") {
		t.Fatalf("mattermost: %q", got)
	}
	if e := mmEscape("[x](https://evil) tag_1 https://atualiza.example/x"); e != `\[x\]\(https://evil\) tag\_1 https://atualiza.example/x` {
		t.Fatalf("escape: %s", e)
	}
	wk.failureNotice(ctx, errFake("no source answered"))
	if len(got) != 2 || !strings.Contains(got[1], "failed") {
		t.Fatalf("failure notice: %q", got)
	}
}

type errFake string

func (e errFake) Error() string { return string(e) }

// The report job with channels but none taking the report does not run: running it would
// mark the news as told to nobody. The next round tells them.
func TestReportWithoutReportChannel(t *testing.T) {
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	ctx := context.Background()
	wk.importChannels(ctx, "ad")
	chans, _ := wk.st.Channels()
	c := chans[0]
	c.Receives = []string{"news"}
	wk.st.UpdateChannel(c, "ad", time.Now())
	res, ok := wk.round(true)(ctx, nil, defaultSchedule(wk.cfg))
	if !ok || !strings.Contains(res, "not sent") || len(w.posts) != 0 {
		t.Fatalf("report: %q posts=%d", res, len(w.posts))
	}
	if s, _ := wk.st.State(); len(s.Notified) != 0 {
		t.Fatal("news marked by a report that was not sent")
	}
	if _, ok := wk.round(false)(ctx, nil, defaultSchedule(wk.cfg)); !ok || len(w.posts) != 1 {
		t.Fatalf("the next round did not tell the news: %d", len(w.posts))
	}
}

// A failure notice goes out even when the round's own time ran out.
func TestFailureNoticeAfterTimeout(t *testing.T) {
	var got int
	mm := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { got++; rw.Write([]byte("ok")) }))
	defer mm.Close()
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	kind, _ := notify.KindByName("mattermost")
	sealed, _ := seal.SealBound(wk.key.PublicHex(), mm.URL+"/hooks/x", kind.Binding("webhook_url", notify.Values{}))
	wk.st.CreateChannel(notify.Channel{Kind: "mattermost", Name: "mm", Enabled: true, Settings: map[string]string{},
		Sealed: map[string]string{"webhook_url": sealed}, Receives: []string{"failures"}}, "ad", time.Now())
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	wk.failureNotice(dead, errFake("round: context deadline exceeded"))
	if got != 1 {
		t.Fatalf("notice not sent: %d", got)
	}
}

// Slack and ntfy (goweb 0.9) get the same lines: Slack with <, > and & escaped, ntfy with
// the header as title.
func TestSlackAndNtfyChannels(t *testing.T) {
	type req struct{ path, body string }
	var got []req
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, req{r.URL.Path, string(b)})
		rw.Write([]byte("ok"))
	}))
	defer srv.Close()
	w := newWorld(t)
	wk, _ := channelWorker(t, w)
	slack, _ := notify.KindByName("slack")
	hook := srv.URL + "/services/SECRET"
	sealed, _ := seal.SealBound(wk.key.PublicHex(), hook, slack.Binding("webhook_url", notify.Values{}))
	wk.st.CreateChannel(notify.Channel{Kind: "slack", Name: "sl", Enabled: true, Settings: map[string]string{},
		Sealed: map[string]string{"webhook_url": sealed}, Receives: []string{"news"}}, "ad", time.Now())
	ntfy, _ := notify.KindByName("ntfy")
	vals := notify.Values{"server": srv.URL}
	topic, _ := seal.SealBound(wk.key.PublicHex(), "updates-topic", ntfy.Binding("topic", vals))
	wk.st.CreateChannel(notify.Channel{Kind: "ntfy", Name: "nt", Enabled: true, Settings: map[string]string{"server": srv.URL},
		Sealed: map[string]string{"topic": topic}, Receives: []string{"news"}}, "ad", time.Now())
	if res, ok := wk.round(false)(context.Background(), nil, defaultSchedule(wk.cfg)); !ok {
		t.Fatal(res)
	}
	var sl, nt *req
	for i := range got {
		switch got[i].path {
		case "/services/SECRET":
			sl = &got[i]
		case "/": // ntfy's JSON publish: topic and title in the body
			nt = &got[i]
		}
	}
	if sl == nil || !strings.Contains(sl.body, "ghcr.io/acme/site") {
		t.Fatalf("slack: %+v", got)
	}
	if nt == nil || !strings.Contains(nt.body, "ghcr.io/acme/site") || !strings.Contains(nt.body, `"topic":"updates-topic"`) || !strings.Contains(nt.body, `"title":"2 new versions`) {
		t.Fatalf("ntfy: %+v", got)
	}
	if e := slackEscape("<!channel> a&b"); e != "&lt;!channel&gt; a&amp;b" {
		t.Fatalf("slack escape: %s", e)
	}
}
