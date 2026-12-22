package main

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/creds"
	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

// publishLists plays the worker: it publishes the lists of its file for the page.
func publishLists(t *testing.T, dir string, rules, watch []string) {
	t.Helper()
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if rules == nil {
		rules = []string{}
	}
	if watch == nil {
		watch = []string{}
	}
	if err := st.putJSON(st.db, "files_seen", filesSeen{Path: "/conf/atualiza.yaml", Rules: rules, Watch: watch, SeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// publishKey plays the worker: it publishes its public key in the database.
func publishKey(t *testing.T, dir string) *seal.Key {
	t.Helper()
	priv, _ := seal.NewPrivate()
	key, _ := seal.ParsePrivate(priv)
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SetMeta("worker_pubkey", key.PublicHex())
	return key
}

func TestCredentialsPage(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	publishLists(t, dir, []string{"git.example/x gitlab https://git.example|g/x"}, nil)
	vi, ad := signedIn(t, ts, "vi"), signedIn(t, ts, "ad")
	if _, body := get(t, ad, ts.URL+"/settings/credentials"); !strings.Contains(body, "has not published its key") || !strings.Contains(body, "git.example") {
		t.Fatal("no key warning or no host slot")
	}
	key := publishKey(t, dir)
	save := url.Values{"service": {"gitlab@git.example"}, "op": {"save"}, "value": {"glpat-SECRET-123456"}}
	if code, _ := post(t, vi, ts.URL+"/settings/credentials", save); code != 403 {
		t.Fatalf("viewer saved: %d", code)
	}
	if code, _ := post(t, ad, ts.URL+"/settings/credentials", url.Values{"service": {"gitlab@evil.example"}, "op": {"save"}, "value": {"x12345678"}}); code != 400 {
		t.Fatalf("a service no file names: %d", code)
	}
	code, body := post(t, ad, ts.URL+"/settings/credentials", save)
	if code != 200 || !strings.Contains(body, "Credential saved") || strings.Contains(body, "SECRET") {
		t.Fatalf("save: %d", code)
	}
	hub := url.Values{"service": {"dockerhub"}, "op": {"save"}, "user": {"ana"}, "value": {"dckr_pat_HUBSECRET"}}
	post(t, ad, ts.URL+"/settings/credentials", hub)
	st, _ := openStore(dbPath(dir), true)
	defer st.Close()
	sealed, _ := st.SealedCredentials()
	if v, err := key.OpenBound(sealed["gitlab@git.example"], creds.Binding("gitlab@git.example")); err != nil || v != "glpat-SECRET-123456" {
		t.Fatalf("sealed gitlab: %q %v", v, err)
	}
	if v, _ := key.OpenBound(sealed["dockerhub"], creds.Binding("dockerhub")); v != "ana:dckr_pat_HUBSECRET" {
		t.Fatalf("sealed hub: %q", v)
	}
	js, _ := st.Jobs(5)
	if len(js) != 2 || js[0].Kind != "test_credential" || js[0].UniqueKey != "test@dockerhub" {
		t.Fatalf("tests queued: %+v", js)
	}
	for _, c := range []string{"/settings/credentials", "/settings", "/"} {
		if _, body := get(t, vi, ts.URL+c); strings.Contains(body, "SECRET") {
			t.Fatalf("a secret on %s", c)
		}
	}
}

func TestNotificationsPage(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	vi, ad := signedIn(t, ts, "vi"), signedIn(t, ts, "ad")
	key := publishKey(t, dir)
	if _, body := get(t, vi, ts.URL+"/settings/notifications"); !strings.Contains(body, "No channel yet") || strings.Contains(body, "Import the environment") {
		t.Fatal("viewer page")
	}
	if code, _ := get(t, vi, ts.URL+"/settings/notifications/form?kind=mastodon"); code != 403 {
		t.Fatalf("viewer form: %d", code)
	}
	if _, body := get(t, ad, ts.URL+"/settings/notifications/form?kind=mastodon"); !strings.Contains(body, `name="f_instance"`) {
		t.Fatal("no form from the kind's fields")
	}
	ch := url.Values{"kind": {"mastodon"}, "name": {"Bot DM"}, "enabled": {"1"}, "receives": {"news", "failures"},
		"f_instance": {"https://bolha.example"}, "f_token": {"MASTO-SECRET-1"}, "f_mention": {"guto"}, "f_visibility": {"direct"}, "f_max_chars": {"1200"}}
	if code, body := post(t, ad, ts.URL+"/settings/notifications/save", ch); code != 200 || !strings.Contains(body, "Channel created") || strings.Contains(body, "MASTO-SECRET") {
		t.Fatalf("create: %d", code)
	}
	st, _ := openStore(dbPath(dir), true)
	defer st.Close()
	chans, _ := st.Channels()
	if len(chans) != 1 || chans[0].Settings["token"] != "" {
		t.Fatalf("stored: %+v", chans)
	}
	m, _ := notify.KindByName("mastodon")
	if v, err := key.OpenBound(chans[0].Sealed["token"], m.Binding("token", chans[0].Settings)); err != nil || v != "MASTO-SECRET-1" {
		t.Fatalf("sealed token: %v", err)
	}
	// moving the channel to another instance without typing the token again is refused
	moved := url.Values{"id": {"1"}, "name": {"Bot DM"}, "enabled": {"1"}, "receives": {"news"}, "f_instance": {"https://evil.example"}, "f_visibility": {"direct"}, "f_max_chars": {"500"}}
	if code, body := post(t, ad, ts.URL+"/settings/notifications/save", moved); code != 422 || !strings.Contains(body, "type this secret again") {
		t.Fatalf("moved without the token: %d", code)
	}
	if code, _ := post(t, ad, ts.URL+"/settings/notifications/state", url.Values{"id": {"1"}, "op": {"delete"}}); code != 409 {
		t.Fatalf("deleted while on: %d", code)
	}
	post(t, ad, ts.URL+"/settings/notifications/state", url.Values{"id": {"1"}, "op": {"test"}})
	if _, body := get(t, vi, ts.URL+"/settings/notifications"); !strings.Contains(body, "Bot DM") || strings.Contains(body, "MASTO-SECRET") || !strings.Contains(body, "https://bolha.example") {
		t.Fatal("viewer list")
	}
	js, _ := st.Jobs(5)
	if len(js) != 1 || js[0].Kind != "test_channel" || js[0].UniqueKey != "test@ch1" {
		t.Fatalf("test job: %+v", js)
	}
}

// Sources: the worker tells the page what it uses; admins set the Git source, which then
// wins over the environment and uses the GitLab credential of its host.
func TestSourcesPage(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	vi, ad := signedIn(t, ts, "vi"), signedIn(t, ts, "ad")
	st, _ := openStore(dbPath(dir), false)
	st.putJSON(st.db, "sources_seen", sourcesSeen{GitOrigin: "env", Git: GitSource{Enabled: true, GitLab: "https://gitlab.example", Project: "g/k8s", Ref: "main", Path: "apps"},
		SSH:   []Target{{Name: "sierra", Addr: "sierra.example:44400", User: "atualiza"}},
		Skips: []Skip{{Target: "sierra", Guest: "ci-runner"}, {Target: "sierra", Guest: "-", Globs: []string{"runner-*-project-*", "FORGEJO-ACTIONS-TASK-*"}}}})
	st.SaveReport(Report{Items: []Item{{Source: "ssh", Where: "sierra/vm1", Image: "a", Tag: "1"}, {Source: "k8s", Where: "app", Image: "b", Tag: "2"}},
		Notes: []string{"sierra: busy: an earlier probe is still running"}})
	st.Close()
	code, body := get(t, vi, ts.URL+"/settings/sources")
	if code != 200 || !strings.Contains(body, "in the environment") || !strings.Contains(body, `value="g/k8s"`) || !strings.Contains(body, "busy: an earlier probe") {
		t.Fatalf("sources page: %d\n%s", code, body)
	}
	if !strings.Contains(body, "sierra/ci-runner") || !strings.Contains(body, "runner-*-project-* FORGEJO-ACTIONS-TASK-*") || !strings.Contains(body, ">all<") {
		t.Errorf("skip lines not on the sources page:\n%s", body)
	}
	bad := url.Values{"enabled": {"1"}, "gitlab": {"http://x"}, "project": {"g/k"}, "ref": {"main"}, "path": {"apps"}}
	if code, _ := post(t, ad, ts.URL+"/settings/sources", bad); code != 422 {
		t.Fatalf("bad source: %d", code)
	}
	trav := url.Values{"enabled": {"1"}, "gitlab": {"https://gitlab.example"}, "project": {"g/k"}, "ref": {"main"}, "path": {"../etc"}}
	if code, _ := post(t, ad, ts.URL+"/settings/sources", trav); code != 422 {
		t.Fatalf("path with ..: %d", code)
	}
	good := url.Values{"enabled": {"1"}, "gitlab": {"https://git.other.example/"}, "project": {"ops/cluster"}, "ref": {"prod"}, "path": {"apps"}}
	if code, _ := post(t, vi, ts.URL+"/settings/sources", good); code != 403 {
		t.Fatalf("viewer saved: %d", code)
	}
	if code, body := post(t, ad, ts.URL+"/settings/sources", good); code != 200 || !strings.Contains(body, "Source saved") {
		t.Fatalf("save: %d", code)
	}
	st, _ = openStore(dbPath(dir), true)
	defer st.Close()
	c := withPageSources(&config{sources: map[string]bool{"ssh": true}, k8sGitLab: "https://gitlab.example", k8sToken: "ENV-TOKEN"}, st)
	if c.k8sToken != "" {
		t.Fatal("the environment's token would go to the page's GitLab host")
	}
	if !c.sources["k8s"] || c.k8sGitLab != "https://git.other.example" || c.k8sProject != "ops/cluster" || c.k8sRef != "prod" {
		t.Fatalf("applied: %+v", c)
	}
	if svcs := servicesFor(&Files{}, c); !slices.Contains(svcs, "gitlab@git.other.example") {
		t.Fatalf("no credential slot for the Git source's host: %v", svcs)
	}
}

// The same host as the environment's keeps the environment's token.
func TestPageSourceKeepsEnvTokenOnSameHost(t *testing.T) {
	st, err := openStore(":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SaveGitSource(GitSource{Enabled: true, GitLab: "https://gitlab.example", Project: "g/other", Ref: "main", Path: "apps"})
	c := withPageSources(&config{sources: map[string]bool{}, k8sGitLab: "https://GitLab.example", k8sToken: "ENV-TOKEN"}, st)
	if c.k8sToken != "ENV-TOKEN" || c.k8sProject != "g/other" {
		t.Fatalf("%+v", c)
	}
}
