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

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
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
	useFileFromEnv(t, t.TempDir(), "panel", "")
	if err := userCLI([]string{"delete", "vi"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	tokens, err := apiTokens(dir, "")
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

// TestUserCLI: `atualiza user` manages the accounts the panel signs in with, built from the
// same sign-in config as the server. Here ATUALIZA_AUTH_CONFIG's local provider has the id
// "team", its own users_file and totp_level: the account lands in that file, its web tokens
// are owned as "team:<name>" and go with it; a sign-in with no local provider is refused.
func TestUserCLI(t *testing.T) {
	dir := testDir(t)
	users := filepath.Join(t.TempDir(), "team-users.json")
	authFile := filepath.Join(dir, "auth.yaml")
	write := func(yml string) {
		if err := os.WriteFile(authFile, []byte(yml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("auth:\n  providers:\n    - {id: team, type: local, totp_level: \"off\", users_file: " + users + "}\n")
	for k, v := range map[string]string{
		"ATUALIZA_AUTH": "", "ATUALIZA_USERS_FILE": "", "ATUALIZA_TOTP_LEVEL": "",
		"ATUALIZA_BASE_URL": "", "ATUALIZA_SECRET": "", // the CLI needs neither the address nor the cookie secret
		"ATUALIZA_AUTH_CONFIG": authFile, "ATUALIZA_AUTH_KEY": strings.Repeat("k", 32),
		"ATUALIZA_DATA": dir, "ATUALIZA_AUDIT_DIR": dir,
	} {
		t.Setenv(k, v)
	}
	run := func(args ...string) (string, error) {
		var out strings.Builder
		var err error
		withFileFromEnv(t, "panel", func() { err = userCLI(args, strings.NewReader("a good long password\n"), &out) })
		return out.String(), err
	}
	if _, err := run("add", "ana", "admin", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(users); err != nil {
		t.Fatalf("the account is not in the provider's users_file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "users.json")); err == nil {
		t.Fatal("the account went to users.json, not the provider's file")
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "ana") {
		t.Fatalf("list: %v %q", err, out)
	}
	tk, err := apiTokens(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tk.CreateOwned("team:ana", auth.Admin, "web", 7, []string{"read"}); err != nil {
		t.Fatal(err)
	}
	if _, err := run("delete", "ana"); err != nil {
		t.Fatal(err)
	}
	if toks, _ := tk.Owned("team:ana"); len(toks) != 0 {
		t.Fatalf("the deleted account's tokens survived: %+v", toks)
	}

	// No local provider: accounts are managed at the provider, the CLI says so (and never
	// writes a users.json nobody signs in with). Mastodon from the file, then from the
	// settings (panel.sign_in.*).
	t.Setenv("X_ID", "id")
	t.Setenv("X_SECRET", "secret")
	write("auth:\n  providers:\n    - {id: m, type: mastodon, instance: https://bolha.us, client_id_env: X_ID, client_secret_env: X_SECRET, roles: {Admins: admin}}\n")
	if _, err := run("list"); err == nil || !strings.Contains(err.Error(), "no local provider") {
		t.Fatalf("a file without a local provider: %v", err)
	}
	t.Setenv("ATUALIZA_AUTH_CONFIG", "")
	t.Setenv("ATUALIZA_INSTANCE", "https://bolha.us")
	t.Setenv("ATUALIZA_CLIENT_ID", "id")
	t.Setenv("ATUALIZA_CLIENT_SECRET", "secret")
	t.Setenv("ATUALIZA_ROLES", "Admins=admin")
	if _, err := run("add", "bo", "viewer", "--password-stdin"); err == nil || !strings.Contains(err.Error(), "no local provider") {
		t.Fatalf("Mastodon sign-in from the variables: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "users.json")); err == nil {
		t.Fatal("an account was written with no local provider")
	}
}
