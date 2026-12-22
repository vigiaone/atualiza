package main

// The family's web rules (open/base/go-app-template, AGENTS.md rules 10, 11, 13, 14, 15):
// security headers on every answer, nothing inline, panics contained, bodies limited, the
// container healthcheck, both families, and the bot's texts in both languages.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestHealthURL(t *testing.T) {
	for listen, want := range map[string]string{
		":8080":          "http://127.0.0.1:8080/healthz",
		"0.0.0.0:9000":   "http://127.0.0.1:9000/healthz",
		"[::]:9000":      "http://127.0.0.1:9000/healthz",
		"127.0.0.1:7000": "http://127.0.0.1:7000/healthz",
		"[::1]:7000":     "http://[::1]:7000/healthz",
	} {
		got, err := healthURL(listen)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", listen, got, err, want)
		}
	}
	if _, err := healthURL("8080"); err == nil {
		t.Error("a bare port without ':' must be rejected")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()
	if code := probeHealth(strings.TrimPrefix(ts.URL, "http://")); code != 0 {
		t.Errorf("probeHealth on a live page: %d", code)
	}
	if code := probeHealth("8080"); code != 1 {
		t.Errorf("probeHealth on a bad address: %d", code)
	}
}

// standardServer: the page with local accounts (vi, ed, ad), and the server behind it.
// env is set on top of monitorsServer's environment.
func standardServer(t *testing.T, env ...string) (*httptest.Server, *server) {
	ts, _, _ := monitorsServer(t)
	for i := 0; i+1 < len(env); i += 2 {
		t.Setenv(env[i], env[i+1])
	}
	cfg, err := loadWebConfigFrom(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	cfg.auth.BaseURL = ts.URL
	s, err := newServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = s.routes()
	return ts, s
}

func checkHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	csp := h.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-") {
		t.Errorf("%s: weak CSP %q", what, csp)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"X-Frame-Options":            "DENY",
		"Cross-Origin-Opener-Policy": "same-origin",
		"Permissions-Policy":         "camera=(), microphone=(), geolocation=()",
	} {
		if h.Get(k) != want {
			t.Errorf("%s: %s = %q, want %q", what, k, h.Get(k), want)
		}
	}
}

var (
	anonPaths   = []string{"/", "/login", "/release-notes", "/api-docs", "/nope", "/assets/style.css", "/healthz", "/robots.txt", "/api/v1/items"}
	signedPaths = []string{"/", "/monitors", "/settings", "/settings/credentials", "/settings/notifications", "/settings/sources", "/release-notes", "/api-docs", "/account", "/api/v1/items"}
)

func TestSecurityHeadersEverywhere(t *testing.T) {
	ts, _ := standardServer(t)
	anon := client(ts)
	for _, p := range anonPaths {
		res, err := anon.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		checkHeaders(t, "anonymous "+p, res.Header)
	}
	c := signedIn(t, ts, "ad")
	for _, p := range signedPaths {
		res, err := c.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("%s signed in: %d", p, res.StatusCode)
		}
		checkHeaders(t, "signed in "+p, res.Header)
	}
}

func TestPagesHaveNothingInline(t *testing.T) {
	ts, _ := standardServer(t)
	inline := regexp.MustCompile(`<style|\sstyle=|\son[a-z]+=`)
	script := regexp.MustCompile(`<script[^>]*>`) // only with src= (a file of our own)
	check := func(c *http.Client, p string) {
		_, body := get(t, c, ts.URL+p)
		if m := inline.FindString(body); m != "" {
			t.Errorf("%s has inline %q, which the CSP blocks", p, m)
		}
		for _, m := range script.FindAllString(body, -1) {
			if !strings.Contains(m, ` src="/`) {
				t.Errorf("%s has an inline script %q, which the CSP blocks", p, m)
			}
		}
	}
	anon := client(ts)
	for _, p := range []string{"/", "/login", "/release-notes", "/api-docs", "/nope"} {
		check(anon, p)
	}
	c := signedIn(t, ts, "ad")
	for _, p := range signedPaths {
		if !strings.HasPrefix(p, "/api/") {
			check(c, p)
		}
	}
}

func TestPanicIsContained(t *testing.T) {
	_, s := standardServer(t)
	h := s.recoverPanics(securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret detail") })))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitors", nil))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("page panic: %d %q", rec.Code, rec.Body.String())
	}
	checkHeaders(t, "page panic", rec.Header())

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/items", nil))
	var e struct{ Error string }
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") || json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Error != "internal" {
		t.Fatalf("API panic: %d %q", rec.Code, rec.Body.String())
	}
	checkHeaders(t, "API panic", rec.Header())
}

// Every POST page route reads at most maxForm, before the CSRF check parses the form:
// /settings/run took any size until 0.16.2.
func TestFormBodiesLimited(t *testing.T) {
	ts, _ := standardServer(t)
	c := signedIn(t, ts, "ed")
	big := url.Values{"kind": {"round"}, "pad": {strings.Repeat("x", maxForm)}}
	if code, _ := post(t, c, ts.URL+"/settings/run", big); code != http.StatusBadRequest {
		t.Errorf("oversized /settings/run: %d, want 400", code)
	}
	if code, body := post(t, c, ts.URL+"/settings/run", url.Values{"kind": {"round"}}); code != 200 || strings.Contains(body, "err_") {
		t.Errorf("small /settings/run: %d", code)
	}
	// the route table: no POST page route without the limit
	h := limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err == nil {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(413)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", maxForm+1))))
	if rec.Code != 413 {
		t.Errorf("limitBody let %d bytes through", maxForm+1)
	}
}

func TestFamily(t *testing.T) {
	// in pt the footer says which family: "parte da" bolha, "parte do" gcn
	for fam, want := range map[string]string{"bolha": webText["pt"]["part_of"] + " <a", "gcn": webText["pt"]["part_of_gcn"] + " <a"} {
		ts, _ := standardServer(t, "ATUALIZA_FAMILY", fam, "ATUALIZA_LANG", "pt")
		_, body := get(t, client(ts), ts.URL+"/")
		for _, w := range []string{`data-family="` + fam + `"`, want} {
			if !strings.Contains(body, w) {
				t.Errorf("%s: page lacks %q", fam, w)
			}
		}
	}
	t.Setenv("ATUALIZA_FAMILY", "blue")
	if _, err := loadWebConfigFrom(os.Getenv); err == nil || !strings.Contains(err.Error(), "ATUALIZA_FAMILY") {
		t.Errorf("family blue: %v", err)
	}
}

// The bot's texts (notify.go): the same keys in pt and en, with the same format verbs in
// the same order, so a message never comes out with %!d(MISSING) in one language.
func TestBotTextsInBothLanguages(t *testing.T) {
	verbs := regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z%]`)
	en, pt := texts["en"], texts["pt"]
	if len(texts) != 2 || en == nil || pt == nil {
		t.Fatalf("languages: %d", len(texts))
	}
	for k, v := range en {
		p, ok := pt[k]
		if !ok || strings.TrimSpace(p) == "" {
			t.Errorf("%q has no pt text", k)
			continue
		}
		if a, b := verbs.FindAllString(v, -1), verbs.FindAllString(p, -1); !slices.Equal(a, b) {
			t.Errorf("%q: en verbs %v, pt verbs %v", k, a, b)
		}
	}
	for k := range pt {
		if _, ok := en[k]; !ok {
			t.Errorf("%q has no en text", k)
		}
	}
}
