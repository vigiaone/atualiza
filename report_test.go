package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/report"
)

// fakeCentral is the platform: it keeps every item it is sent.
type fakeCentral struct {
	mu    sync.Mutex
	items []report.Item
	srv   *httptest.Server
}

func newFakeCentral(t *testing.T) *fakeCentral {
	f := &fakeCentral{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("t", 40) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, err := report.ReadBatch(r.Body)
		if err != nil || b.Component != "atualiza" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.items = append(f.items, b.Items...)
		f.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func centralEnv(url string) func(string) string {
	return func(k string) string {
		return map[string]string{"ATUALIZA_VIGIA_CENTRAL_URL": url, "ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV": "VIGIA_CENTRAL_TOKEN",
			"VIGIA_CENTRAL_TOKEN": strings.Repeat("t", 40), "ATUALIZA_INSTANCE_NAME": "test"}[k]
	}
}

// A round queues what the panel shows, the worker sends it; a dry run queues nothing.
func TestRoundReportsToCentral(t *testing.T) {
	w := newWorld(t)
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	f := newFakeCentral(t)
	c := worldConfig(w, testDir(t))
	c.noReport = true
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rep, err := newReporter(st, centralEnv(f.srv.URL))
	if err != nil || rep == nil {
		t.Fatalf("reporter: %v", err)
	}
	ctx := context.Background()
	if _, err := run(ctx, c, st, roundOpts{dry: true}); err != nil {
		t.Fatal(err)
	}
	if n, _ := (&report.Store{DB: st.db.DB}).Pending(ctx); n != 0 {
		t.Fatalf("a dry run queued %d", n)
	}
	for range 2 { // two rounds, one key: the queue keeps the latest
		if _, err := run(ctx, c, st, roundOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rep.SendOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.items) != 1 || f.items[0].Kind != report.KindAtualizaRound || f.items[0].Key != report.AtualizaRoundKey {
		t.Fatalf("sent: %+v", f.items)
	}
	var got report.AtualizaRound
	dec := json.NewDecoder(bytes.NewReader(f.items[0].Data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	last, _, _ := st.Report()
	state, _ := st.State()
	ups, behind, _, _ := panelUpdates(last, state)
	if got.Total != len(last.Items) || got.Behind != behind || len(got.Updates) != len(ups) || behind == 0 {
		t.Fatalf("round %+v, panel %d lines, %d behind", got, len(ups), behind)
	}
	if got.Updates[0].Name != groupName(ups[0]) || got.Updates[0].Latest != ups[0].Latest || len(got.Updates[0].Where) == 0 {
		t.Errorf("first line: %+v vs %+v", got.Updates[0], ups[0])
	}
}

// Over the platform's limits, lines are cut and the item still fits.
func TestCentralRoundFits(t *testing.T) {
	rep := &Report{At: time.Now()}
	long := strings.Repeat("ação/", 100)
	for i := range 600 {
		rep.Items = append(rep.Items, Item{Source: "ssh", Where: long + string(rune('a'+i%26)) + strings.Repeat("x", i), Image: "example.org/" + long + strings.Repeat("y", i),
			Tag: "1.0." + strings.Repeat("9", 200), Verdict: Verdict{Status: StBehind, Latest: "2.0\x07", Level: "weird"}})
	}
	r := centralRound(rep, &State{Notified: map[string]string{}})
	b, _ := json.Marshal(r)
	if len(b) > report.MaxItemData || len(r.Updates) == 0 || len(r.Updates) > maxCentralUpdates || r.Total != 600 {
		t.Fatalf("%d bytes, %d lines", len(b), len(r.Updates))
	}
	u := r.Updates[0]
	if len(u.Image) > maxCentralText || len(u.Tag) > maxCentralVersion || u.Latest != "2.0" || u.Level != "" {
		t.Errorf("line not fitted: %+v", u)
	}
	if err := (report.Item{Kind: report.KindAtualizaRound, Key: report.AtualizaRoundKey, At: rep.At, Data: b}).Check(); err != nil {
		t.Error(err)
	}
}

// Off without the URL; a bad setting is an error and the token never shows in it.
func TestNewReporterSettings(t *testing.T) {
	st, err := openStore(dbPath(testDir(t)), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if r, err := newReporter(st, func(string) string { return "" }); r != nil || err != nil || len(st.afterRound) != 0 {
		t.Fatal("reporting without a URL")
	}
	bad := func(k string) string {
		return map[string]string{"ATUALIZA_VIGIA_CENTRAL_URL": "http://central.example", "ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV": "VIGIA_CENTRAL_TOKEN"}[k]
	}
	if _, err := newReporter(st, bad); err == nil {
		t.Error("plain http to another host accepted")
	}
	noTok := func(k string) string {
		return map[string]string{"ATUALIZA_VIGIA_CENTRAL_URL": "https://central.example", "ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV": "secret-value-here"}[k]
	}
	if _, err := newReporter(st, noTok); err == nil || strings.Contains(err.Error(), "secret-value-here") {
		t.Errorf("token_env that is not a name: %v", err)
	}
}

// TestReportingPlugsIn: reporting reaches the worker only through the hooks report.go's init
// registers (rule 12): a worker -once start hooks the round, and what it returns sends it;
// `report-all` is a registered command.
func TestReportingPlugsIn(t *testing.T) {
	w := newWorld(t)
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	f := newFakeCentral(t)
	for k, v := range map[string]string{"ATUALIZA_VIGIA_CENTRAL_URL": f.srv.URL, "ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV": "VIGIA_CENTRAL_TOKEN",
		"VIGIA_CENTRAL_TOKEN": strings.Repeat("t", 40), "ATUALIZA_INSTANCE_NAME": "test"} {
		t.Setenv(k, v)
	}
	c := worldConfig(w, testDir(t))
	c.noReport = true
	c.getenv = os.Getenv // the variables above stand for the file's view here
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	var after []func(context.Context)
	for _, start := range workerStarts {
		if fn := start(ctx, &worker{cfg: c, st: st, now: time.Now}, true); fn != nil {
			after = append(after, fn)
		}
	}
	if len(st.afterRound) != 1 || len(after) != 1 {
		t.Fatalf("hooks: %d after-round, %d after-once", len(st.afterRound), len(after))
	}
	if _, err := run(ctx, c, st, roundOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, fn := range after {
		fn(ctx)
	}
	if len(f.items) != 1 || f.items[0].Kind != report.KindAtualizaRound {
		t.Fatalf("sent: %+v", f.items)
	}
	if _, ok := commands["report-all"]; !ok {
		t.Error("report-all is not registered")
	}
}
