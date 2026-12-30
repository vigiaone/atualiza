package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestInfraAPI: with worker.infra_api the infrastructure images are looked up and saved, and
// everything people hear about stays as it was without it: the message, the page's numbers,
// the platform's round, and /updates.
func TestInfraAPI(t *testing.T) {
	type told struct {
		posts  []string
		counts []int
		round  any
	}
	once := func(t *testing.T, infra, infraAPI bool) (told, *Report) {
		w := newWorld(t)
		inner := w.srv.Config.Handler
		w.srv.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v2/repositories/library/redis/tags") {
				_ = json.NewEncoder(rw).Encode(map[string]any{"results": []map[string]string{{"name": "8.2"}, {"name": "7.4"}}})
				return
			}
			inner.ServeHTTP(rw, r)
		})
		c := &config{
			sources: map[string]bool{"k8s": true}, dataDir: testDir(t), lang: "en", loc: time.UTC, noReport: true,
			k8sGitLab: w.srv.URL, k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps",
			mastoURL: w.srv.URL, mastoToken: "bot-token", notifyTo: "guto", infra: infra, infraAPI: infraAPI,
		}
		upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
		defer func() { upstreamBases = nil }()
		if err := round(t, context.Background(), c, false, false); err != nil {
			t.Fatal(err)
		}
		st, err := openStore(dbPath(c.dataDir), true)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		rep, ok, err := st.Report()
		if err != nil || !ok {
			t.Fatalf("report: %v %v", ok, err)
		}
		state := &State{Notified: map[string]string{}}
		_, behind, fresh, major := panelUpdates(rep, state)
		cr := centralRound(rep, state)
		cr.At = time.Time{}
		out := told{counts: []int{behind, fresh, major}, round: cr}
		for _, p := range w.posts {
			out.posts = append(out.posts, p.Get("status"))
		}
		return out, rep
	}
	// a subtest each: its own database on PostgreSQL too
	run := func(t *testing.T, infra, infraAPI bool) (out told, rep *Report) {
		t.Run(fmt.Sprintf("infra=%v,infra_api=%v", infra, infraAPI), func(t *testing.T) { out, rep = once(t, infra, infraAPI) })
		if rep == nil {
			t.FailNow()
		}
		return out, rep
	}
	off, repOff := run(t, false, false)
	on, repOn := run(t, false, true)
	if !reflect.DeepEqual(off, on) {
		t.Errorf("infra_api changed what people hear:\n%+v\n%+v", off, on)
	}
	if len(repOn.Items) != len(repOff.Items)+1 {
		t.Fatalf("items: %d without, %d with", len(repOff.Items), len(repOn.Items))
	}
	found := false
	for _, it := range repOn.Items {
		if it.Image == "redis" {
			found = it.Quiet && it.Infra && it.Verdict.Status == StBehind && it.Verdict.Latest == "8.2"
		} else if it.Quiet {
			t.Errorf("%s is quiet", it.Image)
		}
	}
	if !found {
		t.Errorf("redis not checked for the API: %+v", repOn.Items)
	}
	// worker.infra wins: told like any other image
	both, _ := run(t, true, true)
	if len(both.posts) != 1 || !strings.Contains(both.posts[0], "redis") {
		t.Errorf("infra: %q", both.posts)
	}
}

// TestQuietItemsOnlyInItems: a saved quiet item is in /api/v1/items, marked, never actionable;
// /updates and the page don't count or show it, not even with every image listed.
func TestQuietItemsOnlyInItems(t *testing.T) {
	ts, _, dir := webServer(t, "Sábios")
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	rep, _, err := st.Report()
	if err != nil {
		t.Fatal(err)
	}
	rep.Items = append(rep.Items, Item{Source: "k8s", Where: "db", Image: "quiet/postgres", Tag: "17-alpine", Infra: true, Quiet: true,
		Verdict: Verdict{Status: StFloating, Latest: "18.1-alpine", Level: "major", Pin: "17.6-alpine"}})
	if err := st.SaveReport(*rep); err != nil {
		t.Fatal(err)
	}
	st.Close()
	tk, _ := apiTokens(dir, "")
	tok, _, err := tk.Create("skill", "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	total := func(path string) float64 {
		t.Helper()
		code, v := apiGet(t, ts, ts.URL+path, tok)
		if code != 200 {
			t.Fatalf("%s: %d %v", path, code, v)
		}
		n, _ := v["total"].(float64)
		return n
	}
	if n := total("/api/v1/items"); n != 6 {
		t.Errorf("items: %v", n)
	}
	if n := total("/api/v1/items?actionable=1"); n != 4 {
		t.Errorf("actionable counts the quiet one: %v", n)
	}
	_, v := apiGet(t, ts, ts.URL+"/api/v1/items?quiet=1", tok)
	items, _ := v["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("quiet: %v", v)
	}
	it := items[0].(map[string]any)
	if it["image"] != "quiet/postgres" || it["quiet"] != true || it["actionable"] != false || it["status"] != StFloating {
		t.Errorf("quiet item: %v", it)
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/items?quiet=yes", tok); code != 400 {
		t.Errorf("quiet=yes: %d", code)
	}
	if _, v := apiGet(t, ts, ts.URL+"/api/v1/updates", tok); v["images"] != 5.0 || len(v["updates"].([]any)) != 4 {
		t.Errorf("updates: %v", v)
	}
	c := client(ts)
	get(t, c, ts.URL+"/login")
	for _, p := range []string{"/", "/?all=1"} {
		if _, body := get(t, c, ts.URL+p); strings.Contains(body, "quiet/postgres") || !strings.Contains(body, `<div class="val">5</div>`) {
			t.Errorf("%s shows or counts the quiet image", p)
		}
	}
}
