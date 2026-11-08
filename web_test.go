package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeInstance: OAuth authorize/token/revoke + verify_credentials with a role.
func fakeInstance(t *testing.T, role string, revoked *int) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("scope") != "profile" || q.Get("code_challenge_method") != "S256" {
			w.WriteHeader(400)
			return
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c0de&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("code") != "c0de" || r.PostForm.Get("code_verifier") == "" {
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
	})
	mux.HandleFunc("POST /oauth/revoke", func(w http.ResponseWriter, r *http.Request) { *revoked++ })
	mux.HandleFunc("GET /api/v1/accounts/verify_credentials", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"acct": "ana", "role": map[string]string{"name": role}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func webServer(t *testing.T, role string) (*httptest.Server, *int, string) {
	revoked := 0
	inst := fakeInstance(t, role, &revoked)
	dir := t.TempDir()
	now := time.Now()
	writeJSON(filepath.Join(dir, "report.json"), Report{At: now, Version: "x", Notes: []string{"mail: no access"}, Items: []Item{
		{Source: "k8s", Where: "n8n", Image: "n8nio/n8n", Tag: "2.45.7", Data: "pvc", Verdict: Verdict{Status: StBehind, Latest: "3.1.0", Level: "major"}},
		{Source: "ssh", Where: "zulu/video", Image: "ghcr.io/jitsi/web", Tag: "s-1", Verdict: Verdict{Status: StBehind, Latest: "s-2", Level: "patch"}},
		{Source: "ssh", Where: "zulu/video", Image: "ghcr.io/jitsi/jvb", Tag: "s-1", Verdict: Verdict{Status: StBehind, Latest: "s-2", Level: "patch"}},
		{Source: "ssh", Where: "kuma", Image: "louislam/uptime-kuma", Tag: "2.5.7", Verdict: Verdict{Status: StOK, Latest: "2.5.7"}},
		{Source: "ssh", Where: "x", Image: "<script>alert(1)</script>", Tag: "1", Verdict: Verdict{Status: StBehind, Latest: "2", Level: "major"}},
	}})
	writeJSON(filepath.Join(dir, "state.json"), State{LastReportAt: now.Add(-time.Hour), Log: []Announced{{At: now.Add(-time.Minute), Key: "n8nio/n8n:2.45.7"}}})
	cfg := webConfig{baseURL: "", instance: inst.URL, clientID: "id", clientSecret: "sec", secret: []byte(strings.Repeat("s", 32)),
		roles: []string{"Engenheiros", "Sábios"}, sessionTTL: time.Hour, dataDir: dir, auditDir: dir, lang: "pt", loc: time.UTC}
	s, err := newServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// cookies are __Host- and Secure: the test server must be TLS
	ts := httptest.NewTLSServer(s.routes())
	t.Cleanup(ts.Close)
	s.cfg.baseURL = ts.URL
	return ts, &revoked, dir
}

func client(ts *httptest.Server) *http.Client {
	c := ts.Client()
	c.Jar, _ = cookiejar.New(nil)
	// the fake instance is plain http on another port; follow redirects across both
	return c
}

func get(t *testing.T, c *http.Client, u string) (int, string) {
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestWebLoginAndTable(t *testing.T) {
	ts, revoked, dir := webServer(t, "Sábios")
	c := client(ts)
	code, body := get(t, c, ts.URL+"/")
	if code != 200 || !strings.Contains(body, "Entrar com a instância") || strings.Contains(body, "n8n") {
		t.Fatalf("signed out: %d %s", code, body)
	}
	code, body = get(t, c, ts.URL+"/login")
	if code != 200 || !strings.Contains(body, "Última rodada") {
		t.Fatalf("after login: %d %s", code, body)
	}
	for _, want := range []string{"n8nio/n8n", "3.1.0", "NOVO", "stateful", "ghcr.io/jitsi/{jvb, web}", "mail: no access", "@ana", "&lt;script&gt;", "O que dá para <em>atualizar</em>", "<div class=\"val\">5</div>", "<div class=\"val\">4</div>"} {
		if !strings.Contains(body, want) {
			t.Errorf("table lacks %q", want)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "uptime-kuma") {
		t.Error("unescaped html, or an up-to-date image in the default view")
	}
	if *revoked != 1 {
		t.Errorf("token revoked %d times", *revoked)
	}
	_, all := get(t, c, ts.URL+"/?all=1")
	if !strings.Contains(all, "uptime-kuma") {
		t.Error("?all=1 should list every image")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "access.jsonl"))
	if !strings.Contains(string(b), `"event":"login"`) || !strings.Contains(string(b), `"account":"ana"`) {
		t.Errorf("audit: %s", b)
	}
	// logout from another site is refused; same-origin works
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, _ := c.Do(req)
	if resp.StatusCode != 403 {
		t.Errorf("cross-site logout: %d", resp.StatusCode)
	}
}

func TestWebRoleDenied(t *testing.T) {
	ts, revoked, dir := webServer(t, "Protetores")
	c := client(ts)
	code, body := get(t, c, ts.URL+"/login")
	if code != 403 || !strings.Contains(body, "só para quem tem cargo") {
		t.Errorf("wrong role: %d %s", code, body)
	}
	if _, body := get(t, c, ts.URL+"/"); strings.Contains(body, "n8n") {
		t.Error("a denied login must not leave a session")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "access.jsonl"))
	if *revoked != 1 || !strings.Contains(string(b), "login-denied") {
		t.Errorf("revoked=%d audit=%s", *revoked, b)
	}
	// a forged session cookie is ignored
	u, _ := url.Parse(ts.URL)
	c.Jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: "eyJhIjoiYW5hIn0.forged", Path: "/"}})
	if _, body := get(t, c, ts.URL+"/"); strings.Contains(body, "n8n") {
		t.Error("forged cookie accepted")
	}
}

func TestShortWithLink(t *testing.T) {
	var ups []Update
	for i := 0; i < 40; i++ {
		ups = append(ups, Update{Image: fmt.Sprintf("example/app-%02d", i), Tag: "1.0.0", Latest: "1.1.0", Level: "minor", Where: []string{fmt.Sprintf("k8s:app-%02d", i)}})
	}
	parts := short("Relatório: 40 imagens.", ups, "@guto", 1200, "https://atualiza.example", tr("pt"))
	if len(parts) != 1 {
		t.Fatalf("parts: %d", len(parts))
	}
	p := parts[0]
	if n := len([]rune(p)); n > 1200 {
		t.Errorf("%d chars", n)
	}
	if !strings.Contains(p, "app-00") || !strings.Contains(p, "Lista completa: https://atualiza.example") || strings.Contains(p, "app-39") {
		t.Errorf("short: %s", p)
	}
	if one := short("h", ups[:2], "@g", 1200, "https://x", tr("en")); strings.Contains(one[0], "Full list") {
		t.Error("no link when everything fits")
	}
}

func TestWebLanguages(t *testing.T) {
	for k := range webText["en"] {
		if _, ok := webText["pt"][k]; !ok {
			t.Errorf("pt lacks %q", k)
		}
	}
	for k := range webText["pt"] {
		if _, ok := webText["en"][k]; !ok {
			t.Errorf("en lacks %q", k)
		}
	}
	ts, _, _ := webServer(t, "Sábios")
	c := client(ts)
	get(t, c, ts.URL+"/login")
	_, body := get(t, c, ts.URL+"/?lang=en")
	if !strings.Contains(body, "What can be <em>updated</em>") || !strings.Contains(body, "What the labels mean") || !strings.Contains(body, "take a backup first") {
		t.Errorf("english page: %s", body)
	}
	// the choice sticks (cookie)
	if _, body := get(t, c, ts.URL+"/"); !strings.Contains(body, "What can be") {
		t.Error("language cookie not kept")
	}
	_, body = get(t, c, ts.URL+"/?lang=pt")
	for _, want := range []string{"O que cada etiqueta quer dizer", "faça backup antes", "<span class=\"pill danger\">major</span>", "class=\"on\" aria-current=\"true\">PT"} {
		if !strings.Contains(body, want) {
			t.Errorf("pt page lacks %q", want)
		}
	}
	// a fresh browser asking for English gets English
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	fresh := &http.Client{Transport: ts.Client().Transport} // no cookie jar: a first visit
	resp, err := fresh.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "Sign in with the instance") {
		t.Errorf("Accept-Language ignored: %s", b)
	}
}

// The look (VISUAL.md): the synced stylesheet and atualiza's own are served, cached, and the
// page links both.
func TestWebAssets(t *testing.T) {
	ts, _, _ := webServer(t, "Sábios")
	c := client(ts)
	for _, p := range []string{"/assets/style.css", "/assets/atualiza.css"} {
		resp, err := c.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/css") || resp.Header.Get("Cache-Control") != "public, max-age=3600" || len(b) < 100 {
			t.Errorf("%s: %d %q %q", p, resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Cache-Control"))
		}
		if p == "/assets/style.css" && !strings.HasPrefix(string(b), "/* open/gcn/ui ") {
			t.Error("style.css is not the open/gcn/ui copy")
		}
	}
	_, body := get(t, c, ts.URL+"/")
	for _, want := range []string{`data-family="bolha"`, `/assets/style.css?v=`, `/assets/atualiza.css?v=`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// The CSP allows script and fetch only from 'self', for the bolha-bar the edge injects
// (/__bolha/bar.js and its services.json); never inline, never another origin.
func TestCSPAllowsOnlyTheBar(t *testing.T) {
	rec := httptest.NewRecorder()
	securityHeaders(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'self'; connect-src 'self';") ||
		strings.Count(csp, "script-src") != 1 || strings.Contains(csp, "unsafe-") {
		t.Fatalf("CSP %q", csp)
	}
}
