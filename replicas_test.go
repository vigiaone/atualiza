package main

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/pgkit/pgtest"
)

// startPanel starts one replica the way serve does, with its own connections.
func startPanel(t *testing.T) (*httptest.Server, *server) {
	t.Helper()
	path, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := openStore(dbPath(os.Getenv("ATUALIZA_DATA")), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pc, err := openPanelConfig(path, st)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := pc.rl.Current()
	cfg, err := l.panel(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newServerOn(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	t.Cleanup(s.tokens.Wait)
	ts := httptest.NewTLSServer(s.routes())
	t.Cleanup(ts.Close)
	return ts, s
}

// authTarget is an empty database for ATUALIZA_AUTH_DB, on the backend the tests run on.
func authTarget(t *testing.T) string {
	if os.Getenv(pgtest.BackendEnv) == "postgres" {
		return pgtest.DSN(t)
	}
	return filepath.Join(t.TempDir(), "auth.db")
}

// TestReplicas: with ATUALIZA_AUTH_DB two pages answer as one, the command line included, and
// what the page's folder held is there (decision 0008). In production's shape: a providers file.
func TestReplicas(t *testing.T) {
	const pw = "a good long password"
	dir := testDir(t)
	files := filepath.Join(t.TempDir(), "audit")
	if err := os.Mkdir(files, 0o700); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(dir, "auth.yaml")
	if err := os.WriteFile(authFile, []byte("auth:\n  providers:\n    - {id: team, type: local, totp_level: \"off\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setEnv(t, map[string]string{
		"ATUALIZA_AUTH": "", "ATUALIZA_AUTH_CONFIG": authFile, "ATUALIZA_BASE_URL": "https://x.example",
		"ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey, "ATUALIZA_DATA": dir, "ATUALIZA_AUDIT_DIR": files,
	})
	useFileFromEnv(t, t.TempDir(), "panel", "")
	user := func(args ...string) {
		t.Helper()
		if err := userCLI(args, strings.NewReader(pw+"\n"), io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	token := func(name string) string {
		t.Helper()
		var out bytes.Buffer
		if err := tokenCLI([]string{"add", name, "--days", "1"}, &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	// made while everything was in files
	user("add", "ana", "editor", "--password-stdin")
	old := token("old")

	t.Setenv(authDBEnv, authTarget(t))
	a, _ := startPanel(t)
	// the second one has no folder at all, as a pod without a volume
	if err := os.Rename(files, files+".old"); err != nil {
		t.Fatal(err)
	}
	b, sb := startPanel(t)
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	defer slog.SetDefault(was)

	jar, _ := cookiejar.New(nil) // cookies don't look at the port: one browser, two replicas
	browser := &http.Client{Jar: jar, Transport: a.Client().Transport}
	signIn := func(ts *httptest.Server) {
		t.Helper()
		if code, _ := post(t, browser, ts.URL+"/login", url.Values{"name": {"ana"}, "password": {pw}, "next": {"/"}}); code != 200 {
			t.Fatalf("sign-in: %d", code)
		}
	}
	status := func(ts *httptest.Server, path string) (int, string) {
		t.Helper()
		res, err := browser.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode, res.Request.URL.Path
	}
	in := func(ts *httptest.Server) bool {
		t.Helper()
		code, path := status(ts, "/account")
		return code == 200 && path == "/account"
	}
	signIn(b)
	if !in(a) || !in(b) {
		t.Fatal("signed in at one replica, unknown at the other")
	}
	post(t, browser, a.URL+"/logout", nil)
	if in(a) || in(b) {
		t.Fatal("signed out at one replica, still in")
	}
	// tokens: the old file's, and one made on the command line now
	fresh := token("new")
	for i, ts := range []*httptest.Server{a, b} {
		for _, tok := range []string{old, fresh} {
			if code, _ := apiGet(t, ts, ts.URL+"/api/v1/monitors", tok); code != 200 {
				t.Fatalf("replica %d: a token answers %d", i, code)
			}
		}
		if code, _ := status(ts, "/readyz"); code != 200 {
			t.Fatalf("readyz: %d", code)
		}
	}
	// the command line disables the account under the open session
	signIn(a)
	user("disable", "ana")
	if in(a) || in(b) {
		t.Fatal("a disabled account is still in")
	}
	// nothing went to the files any more, and the access log is in the process log
	if accs, err := (&auth.FileStore{Path: filepath.Join(files+".old", "users.json")}).List(); err != nil || len(accs) != 1 || accs[0].Disabled {
		t.Fatalf("the old file changed: %+v %v", accs, err)
	}
	if l := logged.String(); !strings.Contains(l, `"msg":"access","account":"ana"`) || strings.Contains(l, pw) {
		t.Fatalf("access log: %s", l)
	}
	// a replica that lost the sign-in database takes no requests; the other goes on
	sb.close()
	time.Sleep(1100 * time.Millisecond) // /readyz repeats its answer for a second
	if code, _ := status(a, "/readyz"); code != 200 {
		t.Fatalf("readyz of the good one: %d", code)
	}
	if code, _ := status(b, "/readyz"); code != 503 {
		t.Fatalf("readyz without the sign-in database: %d", code)
	}
}

// TestMonitorsFromTwoReplicas: changes made at the same moment through two pages all stay.
func TestMonitorsFromTwoReplicas(t *testing.T) {
	dir := testDir(t)
	var wg sync.WaitGroup
	const each = 15
	for r := range 2 {
		st, err := openStore(dbPath(dir), false)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				err := st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
					if _, err := st.Meta("rules"); err != nil { // as conflict does: the store is free to be read
						return nil, err
					}
					return append(ms, Monitor{ID: fmt.Sprintf("%d-%d", r, i), Type: "image", Name: "x"}), nil
				})
				if err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if ms, err := st.Monitors(); err != nil || len(ms) != 2*each {
		t.Fatalf("%d monitors, want %d (%v)", len(ms), 2*each, err)
	}
}

// The worker refuses the page's sign-in database.
func TestWorkerRefusesAuthDB(t *testing.T) {
	t.Setenv(authDBEnv, filepath.Join(t.TempDir(), "auth.db"))
	if code := runWorker([]string{"-once"}); code != 2 {
		t.Fatalf("exit %d", code)
	}
}
