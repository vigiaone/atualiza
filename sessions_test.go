package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestLogoutEndsTheSession: after sign-out a copy of the session cookie no longer opens a
// signed-in page, and the revocation is kept in <ATUALIZA_AUDIT_DIR>/sessions.json (goweb 0015).
func TestLogoutEndsTheSession(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	c := signedIn(t, ts, "vi")
	u, _ := url.Parse(ts.URL)
	copied := c.Jar.Cookies(u)
	if len(copied) == 0 {
		t.Fatal("no session cookie")
	}
	noRedirect := &http.Client{Transport: ts.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	withCopy := func() *http.Response {
		req, _ := http.NewRequest("GET", ts.URL+"/account", nil)
		for _, k := range copied {
			req.AddCookie(k)
		}
		res, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	if res := withCopy(); res.StatusCode != 200 {
		t.Fatalf("the copy before sign-out: %d", res.StatusCode)
	}
	post(t, c, ts.URL+"/logout", nil)
	if res := withCopy(); res.StatusCode != http.StatusFound || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("a copied cookie survived sign-out: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if st, err := os.Stat(filepath.Join(dir, "sessions.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("sessions file not written: %v", err)
	}
}

// TestUserDeleteRevokesTokens: deleting a local account with `atualiza user delete` revokes
// the API tokens it made on the web (goweb 0015).
func TestUserDeleteRevokesTokens(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	c := signedIn(t, ts, "vi")
	_, body := post(t, c, ts.URL+"/api-docs", url.Values{"action": {"create"}, "name": {"script"}, "days": {"7"}})
	tok := regexp.MustCompile(`atualiza_[0-9a-f]{16}_[A-Za-z0-9_-]+`).FindString(body)
	if tok == "" {
		t.Fatal("no token on the page")
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/items", tok); code != 200 {
		t.Fatalf("the token reads: %d", code)
	}
	t.Setenv("ATUALIZA_AUDIT_DIR", dir)
	if err := userCLI([]string{"delete", "vi"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	tokens, err := apiTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	if toks, err := tokens.List(); err != nil || len(toks) != 0 {
		t.Fatalf("the account's tokens are still stored: %v %+v", err, toks)
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/items", tok); code != http.StatusUnauthorized {
		t.Fatalf("a deleted account's token still reads: %d", code)
	}
}
