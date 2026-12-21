package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/creds"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

func TestCredentialServices(t *testing.T) {
	rules := []Rule{
		{Pattern: "a", Kind: "gitlab", Target: "https://GitLab.Example|g/a"},
		{Pattern: "b", Kind: "build", Build: "gitea", Target: "https://codeberg.org|f/b"},
		{Pattern: "c", Kind: "github", Target: "o/c"},
		{Pattern: "d", Kind: "gitlab", Target: "http://plain.example|g/d"}, // not https: no slot
	}
	ws := []Watch{{Name: "pmg", Kind: "gitlab", Target: "https://gitlab.example|pmg/pmg"}}
	got := credentialServices(rules, ws)
	want := []string{"github", "dockerhub", "forgejo@codeberg.org", "gitlab@gitlab.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("services: %v", got)
	}
}

// A GitLab or Forgejo token goes only to its own host: a monitor naming another base URL
// asks there without it.
func TestHostTokensStayOnTheirHost(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	handler := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen[name] = r.Header.Get("Authorization")
			mu.Unlock()
			json.NewEncoder(w).Encode([]map[string]string{{"tag_name": "v1.0.0"}})
		}
	}
	mine := httptest.NewTLSServer(handler("mine"))
	defer mine.Close()
	other := httptest.NewTLSServer(handler("other"))
	defer other.Close()
	host := strings.TrimPrefix(mine.URL, "https://")
	up := &Upstream{HTTP: mine.Client(), UserAgent: "t", HostTokens: map[string]string{"gitlab@" + host: "SECRET", "forgejo@" + host: "FSECRET"}}
	other.Client() // same test CA
	ctx := context.Background()
	if _, err := up.gitlabTags(ctx, mine.URL, "g/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := up.gitlabTags(ctx, other.URL, "g/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := up.giteaTags(ctx, mine.URL, "f/b"); err != nil {
		t.Fatal(err)
	}
	if seen["mine"] != "token FSECRET" || seen["other"] != "" {
		t.Fatalf("authorization sent: %v", seen)
	}
	seen = map[string]string{}
	up.gitlabTags(ctx, mine.URL, "g/a")
	if seen["mine"] != "Bearer SECRET" {
		t.Fatalf("gitlab token: %v", seen)
	}
	// plain http never carries a token
	if up.hostToken("gitlab", "http://"+host) != "" {
		t.Fatal("token over http")
	}
}

// The worker opens what the page sealed, uses it over the environment's, and tells the
// page what is in use; a test checks the token's scopes without ever printing it.
func TestWorkerCredentials(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer clean-token-1":
			w.Header().Set("X-Oauth-Scopes", "")
		case "Bearer scoped-token-1":
			w.Header().Set("X-Oauth-Scopes", "repo, admin:org")
		default:
			w.WriteHeader(401)
		}
		w.Write([]byte("{}"))
	}))
	defer gh.Close()
	old := credentialAPIs
	credentialAPIs.GitHub = gh.URL
	defer func() { credentialAPIs = old }()

	priv, err := seal.NewPrivate()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := seal.ParsePrivate(priv)
	c := &config{dataDir: testDir(t), loc: time.UTC, ghToken: "env-token"}
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &worker{cfg: c, st: st, key: key, now: time.Now, credClient: gh.Client()}
	now := time.Now().UTC()
	for svc, v := range map[string]string{"github": "clean-token-1", "gitlab@git.example": "gl-token-1", "dockerhub": "ana:hub-token-1"} {
		sealed, _ := seal.SealBound(key.PublicHex(), v, creds.Binding(svc))
		st.SaveCredential(svc, sealed, "ad", now)
	}
	services := []string{"github", "dockerhub", "gitlab@git.example", "forgejo@codeberg.org"}
	got := w.withCredentials(services)
	if got.ghToken != "clean-token-1" || got.hubLogin != "ana:hub-token-1" || got.hostTokens["gitlab@git.example"] != "gl-token-1" || c.ghToken != "env-token" {
		t.Fatalf("config: %+v", got)
	}
	list, _ := st.Credentials(services)
	use := map[string]string{}
	for _, x := range list {
		use[x.Service] = x.InUse
	}
	if use["github"] != "web" || use["forgejo@codeberg.org"] != "none" {
		t.Fatalf("in use: %v", use)
	}
	// a sealed value moved to another service does not open
	all, _ := st.SealedCredentials()
	st.SaveCredential("forgejo@codeberg.org", all["gitlab@git.example"], "x", now)
	if w.withCredentials(services).hostTokens["forgejo@codeberg.org"] != "" {
		t.Fatal("a credential opened under another service")
	}
	res, ok := w.testCredential(context.Background(), "github")
	if !ok || !strings.Contains(res, "no scopes") || strings.Contains(res, "clean-token-1") {
		t.Fatalf("test: %q %v", res, ok)
	}
	sealed, _ := seal.SealBound(key.PublicHex(), "scoped-token-1", creds.Binding("github"))
	st.SaveCredential("github", sealed, "ad", now)
	if res, ok := w.testCredential(context.Background(), "github"); ok || !strings.Contains(res, "has scopes") {
		t.Fatalf("scoped token: %q %v", res, ok)
	}
	_ = url.Values{}
}

// A web monitor never carries a host token, even to the token's own host, and its lookup
// never reuses one made with the token.
func TestWebMonitorsGetNoHostTokens(t *testing.T) {
	var got []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.Write([]byte(`[{"tag_name":"v1.0.0"}]`))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	up := &Upstream{HTTP: srv.Client(), UserAgent: "t", HostTokens: map[string]string{"gitlab@" + host: "SECRET"}}
	file := []Rule{{Pattern: "registry.x/a", Kind: "gitlab", Target: srv.URL + "|g/a"}}
	web := []Rule{{Pattern: "registry.x/b", Kind: "gitlab", Target: srv.URL + "|g/a", Web: true}}
	up.Check(context.Background(), file, "registry.x/a", "v0.9.0")
	up.Check(context.Background(), web, "registry.x/b", "v0.9.0")
	up.checkWatch(context.Background(), Rule{Kind: "gitlab", Target: srv.URL + "|g/a", Web: true}, "v0.9.0")
	if len(got) != 2 || got[0] != "Bearer SECRET" || got[1] != "" {
		t.Fatalf("authorization per lookup: %q", got)
	}
	if _, err := up.fetchTags(context.Background(), "gitea", srv.URL+"|../admin"); err == nil {
		t.Fatal("a .. path was used")
	}
}

// GitHub and Docker Hub credentials don't serve web monitors either, and a lookup made
// with one is never reused for a web monitor.
func TestWebMonitorsAnonymousEverywhere(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/auth/token" {
			w.Write([]byte(`{"access_token":"JWT"}`))
			return
		}
		got = append(got, r.URL.Path+" "+r.Header.Get("Authorization"))
		if strings.HasPrefix(r.URL.Path, "/repos/") {
			w.Write([]byte(`[{"tag_name":"v1.0.0"}]`))
			return
		}
		w.Write([]byte(`{"results":[{"name":"1.0.0"}]}`))
	}))
	defer srv.Close()
	up := &Upstream{HTTP: srv.Client(), UserAgent: "t", GitHub: srv.URL, Hub: srv.URL, GitHubToken: "GH", HubLogin: "ana:HUB", TTL: time.Hour}
	ctx := context.Background()
	up.Tags(ctx, "github", "o/r")
	up.Tags(ctx, "hub", "o/i")
	web := withoutHostTokens(ctx)
	up.Tags(web, "github", "o/r")
	up.Tags(web, "hub", "o/i")
	want := []string{"/repos/o/r/releases Bearer GH", "/v2/repositories/o/i/tags/ Bearer JWT", "/repos/o/r/releases ", "/v2/repositories/o/i/tags/ "}
	if !slices.Equal(got, want) {
		t.Fatalf("lookups:\n%q", got)
	}
}
