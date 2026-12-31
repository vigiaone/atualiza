package main

import (
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

func mapEnv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func setEnv(t *testing.T, m map[string]string) {
	t.Helper()
	for k, v := range m {
		t.Setenv(k, v)
	}
}

// fake secrets (never real ones in tests)
var (
	fakeSecret  = strings.Repeat("s", 40)
	fakeAuthKey = strings.Repeat("k", 40)
)

// prodWorker016 is the worker's environment at 0.16.3 (infra-config atualiza/setup.sh: env,
// db.env, worker.env, central.env), secrets faked; prodWorker10 is what stays in 1.0.
func prodWorker016(conf string) map[string]string {
	return map[string]string{
		"ATUALIZA_SOURCES": "k8s ssh watch", "ATUALIZA_K8S_GITLAB": "https://gitlab.gutocarvalho.net",
		"ATUALIZA_K8S_PROJECT": "open/gcn/k8s-config", "ATUALIZA_CONFIG": conf,
		"ATUALIZA_SSH_KEY": "/config/id_ed25519", "ATUALIZA_SSH_KNOWN_HOSTS": "/config/known_hosts",
		"ATUALIZA_MASTODON_URL": "https://bolha.us", "ATUALIZA_MASTODON_TOKEN": "fake-masto-token",
		"ATUALIZA_NOTIFY_TO": "gutocarvalho", "ATUALIZA_LANG": "pt", "ATUALIZA_TIMEZONE": "America/Sao_Paulo",
		"ATUALIZA_REPORT": "daily 9", "ATUALIZA_PUSH_URL": "https://kuma.example/api/push/fake",
		"ATUALIZA_GITHUB_TOKEN": "fake-gh-token", "ATUALIZA_REPORT_URL": "https://atualiza.gutocarvalho.net",
		"ATUALIZA_MONITORS": "/web/monitors.json", "ATUALIZA_DB": "postgres://atualiza@127.0.0.1:5432/atualiza",
		"ATUALIZA_WORKER_KEY": "fake-worker-key", "ATUALIZA_VIGIA_CENTRAL_URL": "https://app.vigia.one",
		"ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV": "VIGIA_CENTRAL_TOKEN", "ATUALIZA_INSTANCE_NAME": "atualiza (kuma)",
		"VIGIA_CENTRAL_TOKEN": strings.Repeat("c", 40),
	}
}

func prodWorker10(conf string) map[string]string {
	return map[string]string{
		"ATUALIZA_CONFIG": conf, "ATUALIZA_MASTODON_TOKEN": "fake-masto-token",
		"ATUALIZA_PUSH_URL": "https://kuma.example/api/push/fake", "ATUALIZA_GITHUB_TOKEN": "fake-gh-token",
		"ATUALIZA_DB": "postgres://atualiza@127.0.0.1:5432/atualiza", "ATUALIZA_WORKER_KEY": "fake-worker-key",
		"VIGIA_CENTRAL_TOKEN": strings.Repeat("c", 40),
	}
}

// prodProviders is web-gcn-setup.sh's providers file (step 6): ids local and vigia.
func prodProviders(audit string) string {
	return `auth:
  providers:
    - id: local
      type: local
      label: Conta local
      users_file: ` + audit + `/users.json
      totp_level: "off"
      trusted_proxies: ["172.31.250.0/24"]
    - id: vigia
      type: oidc
      label: Vigia
      issuer: https://central.vigia.one
      client_id_env: ATUALIZA_LOGIN_CLIENT_ID
      client_secret_env: ATUALIZA_LOGIN_CLIENT_SECRET
      scopes: [openid, profile, email]
      roles_claim: "urn:zitadel:iam:org:project:404566475311939586:roles"
      roles_org: "404566475563597826"
      roles: {owner: admin, admin: admin, editor: editor, viewer: viewer}
      end_session: true
`
}

func prodPanel016(conf, audit, providers string) map[string]string {
	return map[string]string{
		"ATUALIZA_BASE_URL": "https://atualiza.gutocarvalho.net", "ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey,
		"ATUALIZA_TRUSTED_PROXIES": "172.31.250.0/24", "ATUALIZA_FAMILY": "gcn", "ATUALIZA_SITE": "gutocarvalho.net",
		"ATUALIZA_SITE_URL": "https://gutocarvalho.net", "ATUALIZA_LANG": "pt", "ATUALIZA_TIMEZONE": "America/Sao_Paulo",
		"ATUALIZA_DATA": "/data", "ATUALIZA_AUDIT_DIR": audit, "ATUALIZA_MONITORS": "/monitors/monitors.json",
		"ATUALIZA_AUTH_CONFIG": providers, "ATUALIZA_LOGIN_CLIENT_ID": "fake-client-id",
		"ATUALIZA_LOGIN_CLIENT_SECRET": "fake-client-secret", "ATUALIZA_DB": "postgres://atualiza@pg-kuma:5432/atualiza",
	}
}

func prodPanel10(conf, audit string) map[string]string {
	return map[string]string{
		"ATUALIZA_CONFIG": conf, "ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey,
		"ATUALIZA_DATA": "/data", "ATUALIZA_AUDIT_DIR": audit,
		"ATUALIZA_LOGIN_CLIENT_ID": "fake-client-id", "ATUALIZA_LOGIN_CLIENT_SECRET": "fake-client-secret",
		"ATUALIZA_DB": "postgres://atualiza@pg-kuma:5432/atualiza",
	}
}

// prodFile writes testdata/production-settings.yaml with the providers file at a test path.
func prodFile(t *testing.T) (conf, audit, providers string) {
	t.Helper()
	dir := t.TempDir()
	audit = filepath.Join(dir, "audit")
	providers = filepath.Join(dir, "auth.yaml")
	if err := os.WriteFile(providers, []byte(prodProviders(audit)), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/production-settings.yaml")
	if err != nil {
		t.Fatal(err)
	}
	conf = filepath.Join(dir, "atualiza.yaml")
	if err := os.WriteFile(conf, []byte(strings.Replace(string(b), "/auth/auth.yaml", providers, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return conf, audit, providers
}

func sameWorker(t *testing.T, want, got *config) {
	t.Helper()
	if want.loc.String() != got.loc.String() {
		t.Errorf("timezone: %s, want %s", got.loc, want.loc)
	}
	w, g := *want, *got
	w.loc, g.loc, w.loaded, g.loaded, w.getenv, g.getenv = nil, nil, nil, nil, nil, nil
	if !reflect.DeepEqual(w, g) {
		t.Errorf("worker config differs:\nwant %+v\ngot  %+v", w, g)
	}
}

// 1.0 with production's file and trimmed environment builds the worker 0.16.3 built from its
// variables: every setting, the secrets, and the central platform's settings and token.
func TestProductionWorkerSame016(t *testing.T) {
	conf, _, _ := prodFile(t)
	old := mapEnv(prodWorker016(conf))
	want, err := v016LoadConfig(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := refuseFormerEnv(mapEnv(prodWorker10(conf))); err != nil {
		t.Fatalf("the trimmed environment is refused: %v", err)
	}
	if err := refuseFormerEnv(old); err == nil {
		t.Fatal("0.16.3's environment is not refused")
	}
	l, err := readFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.worker(mapEnv(prodWorker10(conf)))
	if err != nil {
		t.Fatal(err)
	}
	sameWorker(t, want, got)
	if len(got.loaded.Targets) != 1 || len(got.loaded.Rules) != 1 {
		t.Errorf("lists: %s", got.loaded.summary())
	}
	wc, gc := centralSettings(old), centralSettings(got.getenv)
	if wc != gc || old("ATUALIZA_INSTANCE_NAME") != got.getenv("ATUALIZA_INSTANCE_NAME") {
		t.Errorf("central: %+v %q, want %+v %q", gc, got.getenv("ATUALIZA_INSTANCE_NAME"), wc, old("ATUALIZA_INSTANCE_NAME"))
	}
	wt, err1 := wc.Token(centralWhere, old)
	gt, err2 := gc.Token(centralWhere, got.getenv)
	if err1 != nil || err2 != nil || wt != gt {
		t.Errorf("central token: %v %v, same %v", err1, err2, wt == gt)
	}
	// the same through the variables-to-file conversion the other tests use
	p := filepath.Join(t.TempDir(), "atualiza.yaml")
	if err := os.WriteFile(p, fileFromEnv(t, "worker", old), 0o600); err != nil {
		t.Fatal(err)
	}
	l2, err := readFile(p)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := l2.worker(mapEnv(prodWorker10(conf)))
	if err != nil {
		t.Fatal(err)
	}
	got2.configFile = conf
	sameWorker(t, want, got2)
}

// The panel: production's providers file (ids local and vigia, client id and secret named by
// client_id_env/client_secret_env) gives the same sign-in through panel.sign_in.providers_file
// as through ATUALIZA_AUTH_CONFIG, and the same page settings.
func TestProductionPanelSame016(t *testing.T) {
	conf, audit, providers := prodFile(t)
	want, err := v016LoadWebConfig(mapEnv(prodPanel016(conf, audit, providers)))
	if err != nil {
		t.Fatal(err)
	}
	env10 := mapEnv(prodPanel10(conf, audit))
	if err := refuseFormerEnv(env10); err != nil {
		t.Fatalf("the trimmed environment is refused: %v", err)
	}
	l, err := readFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.panel(env10)
	if err != nil {
		t.Fatal(err)
	}
	if want.loc.String() != got.loc.String() {
		t.Errorf("timezone: %s, want %s", got.loc, want.loc)
	}
	want.updates = true                        // new in 1.6, on unless the file says otherwise
	want.feedback = feedbackConfig("", "", "") // new in 1.9, the same
	w, g := want, got
	w.loc, g.loc = nil, nil
	if !reflect.DeepEqual(w, g) {
		t.Errorf("panel config differs:\nwant %+v\ngot  %+v", w, g)
	}
	var ids []string
	for _, p := range got.auth.Providers {
		switch v := p.(type) {
		case *auth.Local:
			ids = append(ids, v.ID)
		case *auth.OIDC:
			ids = append(ids, v.ID)
		}
	}
	if !slices.Equal(ids, []string{"local", "vigia"}) {
		t.Fatalf("provider ids: %v", ids)
	}
	o, ok := got.auth.Providers[1].(*auth.OIDC)
	if !ok || o.ClientID != "fake-client-id" || o.ClientSecret != "fake-client-secret" {
		t.Fatal("the vigia provider's client is not the one its variables name")
	}
}

// Since 1.0 a setting in the environment stops the start, naming the variable and the key,
// never the value; an empty variable (docker compose's ${X:-}) is not one.
func TestFormerVariablesRefused(t *testing.T) {
	const value = "zz-former-value-9"
	names := append(slices.Clone(formerLists), envNames()...)
	for _, name := range names {
		k, isKey := keyFor(name, "*")
		if isKey && k.secret {
			continue
		}
		t.Run(name, func(t *testing.T) {
			err := refuseFormerEnv(mapEnv(map[string]string{name: value}))
			if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), value) {
				t.Fatalf("%v", err)
			}
			if isKey && !strings.Contains(err.Error(), k.key) {
				t.Fatalf("the key is not named: %v", err)
			}
			if err := refuseFormerEnv(mapEnv(map[string]string{name: " "})); err != nil {
				t.Fatalf("an empty variable is refused: %v", err)
			}
		})
	}
	// the secrets, where the process runs and names a configuration chose stay
	ok := map[string]string{"ATUALIZA_MASTODON_TOKEN": "x", "ATUALIZA_GITHUB_TOKEN": "x", "ATUALIZA_K8S_TOKEN": "x",
		"ATUALIZA_PUSH_URL": "x", "ATUALIZA_CLIENT_SECRET": "x", "ATUALIZA_LOGIN_CLIENT_ID": "x", "VIGIA_CENTRAL_TOKEN": "x"}
	for _, v := range envOnly {
		ok[v] = "x"
	}
	if err := refuseFormerEnv(mapEnv(ok)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ATUALIZA_CONFIG", "")
	if _, err := configPath(); err == nil || !strings.Contains(err.Error(), "ATUALIZA_CONFIG is required") {
		t.Fatalf("no file: %v", err)
	}
	t.Setenv("ATUALIZA_FAMILY", "gcn")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "panel.family") {
		t.Fatalf("the command line with a former variable: %v", err)
	}
	if code := runWorker([]string{"-once"}); code != 2 {
		t.Fatalf("the worker with a former variable: %d", code)
	}
	if err := serve(); err == nil || !strings.Contains(err.Error(), "ATUALIZA_FAMILY") {
		t.Fatalf("the panel with a former variable: %v", err)
	}
}

// The file is the only source of a setting: a key it leaves out takes the default, whatever
// the variable says (the start refuses the variable before, refuseFormerEnv), and the secrets
// come from their variables or the ones a *_env key names.
func TestFileIsTheOnlySource(t *testing.T) {
	l, err := parseFile("atualiza.yaml", []byte("worker:\n  sources: [watch]\n  mastodon: {token_env: MASTO_TOKEN}\n"))
	if err != nil {
		t.Fatal(err)
	}
	env := mapEnv(map[string]string{"ATUALIZA_LANG": "pt", "ATUALIZA_REPORT": "off", "MASTO_TOKEN": "t1",
		"ATUALIZA_MASTODON_TOKEN": "t0", "ATUALIZA_GITHUB_TOKEN": "g0", "ATUALIZA_DATA": "/srv/atualiza"})
	c, err := l.worker(env)
	if err != nil {
		t.Fatal(err)
	}
	if c.lang != "en" || c.noReport || c.reportHour != 9 || c.mastoToken != "t1" || c.ghToken != "g0" || c.dataDir != "/srv/atualiza" {
		t.Fatalf("%+v", c)
	}
}

// *_env keys name their own variable or one outside ATUALIZA_*; never another ATUALIZA_*, a
// VIGIA_CENTRAL_* one or a variable another key names.
func TestSecretEnvRules(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"another atualiza variable": {"worker:\n  github_token_env: ATUALIZA_SECRET\n", "worker.github_token_env: ATUALIZA_SECRET is atualiza's own variable"},
		"the central's token":       {"worker:\n  k8s: {token_env: VIGIA_CENTRAL_TOKEN}\n", "holds the central platform's token"},
		"named twice":               {"worker:\n  github_token_env: TOK\n  k8s: {token_env: TOK}\n", "worker.k8s.token_env: TOK is already named by worker.github_token_env"},
		"named by the central":      {"worker:\n  vigia_central: {url: 'https://c.example', token_env: VIGIA_CENTRAL_T}\npanel:\n  sign_in: {client_secret_env: VIGIA_CENTRAL_T}\n", "holds the central platform's token"},
		"bad name":                  {"panel:\n  sign_in: {client_secret_env: 'a b'}\n", "panel.sign_in.client_secret_env"},
		"central outside prefix":    {"worker:\n  vigia_central: {url: 'https://c.example', token_env: MY_TOKEN}\n", "worker.vigia_central.token_env"},
		"empty":                     {"lang: ''\n", "lang: empty"},
		"unknown key":               {"worker:\n  sorces: [k8s]\n", "sorces"},
		"secret pasted":             {"worker:\n  mastodon: {token: abc}\n", "token"},
	} {
		if _, err := parseFile("atualiza.yaml", []byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	l, err := parseFile("atualiza.yaml", []byte("worker:\n  sources: [watch]\n  push_url_env: ATUALIZA_PUSH_URL\n  k8s: {token_env: K8S_RO}\n"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.worker(mapEnv(map[string]string{"ATUALIZA_PUSH_URL": "p", "K8S_RO": "k", "ATUALIZA_K8S_TOKEN": "old"}))
	if err != nil || c.pushURL != "p" || c.k8sToken != "k" {
		t.Fatalf("%v %+v", err, c)
	}
}

// An error about a setting names its key and never shows the value, whatever the key.
func TestErrorsNeverShowValues(t *testing.T) {
	const bad = "zz-SENTINEL-9"
	env := mapEnv(map[string]string{"ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey})
	for _, k := range fileKeys {
		if k.key == "worker.max_chars" || k.key == "worker.infra" || k.key == "worker.infra_api" || k.key == "panel.sign_in.oidc.end_session" {
			continue // numbers and booleans: confkit's decode error, which never shows a value
		}
		val := bad
		if slices.Contains([]string{"worker.sources", "worker.mastodon.notify_to", "panel.trusted_proxies",
			"panel.sign_in.global_admins", "panel.sign_in.roles", "panel.sign_in.oidc.scopes"}, k.key) {
			val = "[" + bad + "]"
		}
		parts := strings.Split(k.key, ".")
		var y strings.Builder
		for i, p := range parts {
			y.WriteString(strings.Repeat("  ", i) + p + ":")
			if i < len(parts)-1 {
				y.WriteString("\n")
			}
		}
		y.WriteString(" " + val + "\n")
		body := y.String()
		if !strings.HasPrefix(k.key, "worker.") {
			body += "worker:\n  sources: [watch]\n"
		} else if k.key != "worker.sources" {
			body = strings.Replace(body, "worker:\n", "worker:\n  sources: [watch]\n", 1)
		}
		if strings.HasPrefix(k.key, "panel.") && k.key != "panel.base_url" {
			body = strings.Replace(body, "panel:\n", "panel:\n  base_url: https://x.example\n", 1)
		}
		l, err := parseFile("atualiza.yaml", []byte(body))
		if err == nil {
			_, err = l.panel(env)
		}
		if err != nil && strings.Contains(err.Error(), bad) {
			t.Errorf("%s: the value is in the error: %v", k.key, err)
		}
	}
}

// Every ATUALIZA_* name the code reads is a key of the file, or one of the few that stay in
// the environment: a new setting cannot skip the file.
func TestEveryVariableIsAKeyOrEnvOnly(t *testing.T) {
	re := regexp.MustCompile(`ATUALIZA_[A-Z0-9_]*[A-Z0-9]`)
	known := slices.Concat(envOnly, formerLists, envNames())
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllString(string(b), -1) {
			if slices.Contains(known, m) || slices.ContainsFunc(known, func(k string) bool { return strings.HasPrefix(k, m+"_") }) {
				continue
			}
			t.Errorf("%s: %s is neither a key of atualiza.yaml nor in envOnly", f, m)
		}
	}
}

// config.example.yaml names every key, and what it sets loads for both processes.
func TestExampleSetsEveryKey(t *testing.T) {
	b, err := os.ReadFile("config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, k := range fileKeys {
		parts := strings.Split(k.key, ".")
		leaf := parts[len(parts)-1]
		if !regexp.MustCompile(`(?m)^\s*(#\s*)?` + regexp.QuoteMeta(leaf) + `:`).MatchString(text) {
			t.Errorf("config.example.yaml lacks %s", k.key)
		}
	}
	l, err := parseFile("config.example.yaml", b)
	if err != nil {
		t.Fatal(err)
	}
	env := mapEnv(map[string]string{"ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey})
	if _, err := l.panel(env); err != nil {
		t.Fatalf("the example does not load: %v", err)
	}
}

// The panel reads the file again: lang changes at once, the rest waits for a restart (named in
// the log); a broken file is refused and the one in force stays; a restart on it starts on the
// panel's last good copy.
func TestPanelConfigReload(t *testing.T) {
	_, dir, _ := monitorsServer(t)
	t.Setenv("ATUALIZA_AUDIT_DIR", dir)
	p := useFileFromEnv(t, t.TempDir(), "panel", "")
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pc, err := openPanelConfig(p, st)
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
	if s.liveLang() != "en" {
		t.Fatalf("lang %s", s.liveLang())
	}
	body, _ := os.ReadFile(p)
	// yaml.v3 writes four spaces a level
	next := strings.Replace(strings.Replace(string(body), "lang: en", "lang: pt", 1), "panel:\n", "panel:\n    family: gcn\n", 1)
	if err := os.WriteFile(p, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := pc.rl.Check(); err != nil || !changed {
		t.Fatalf("reload: %v %v\n%s", changed, err, next)
	}
	nl, _ := pc.rl.Current()
	s.applyConfig(pc, nl)
	if s.liveLang() != "pt" || !slices.Equal(pc.pending, []string{"panel.family"}) {
		t.Fatalf("live %s, pending %v", s.liveLang(), pc.pending)
	}
	// broken: refused, the one in force stays
	if err := os.WriteFile(p, []byte(strings.Replace(next, "family: gcn", "famly: gcn", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := pc.rl.Check(); err == nil {
		t.Fatal("a broken file was taken")
	}
	// a restart on it starts on the panel's own copy
	pc2, err := openPanelConfig(p, st)
	if err != nil {
		t.Fatalf("restart on a broken file: %v", err)
	}
	if l2, status := pc2.rl.Current(); !status.FromLastGood || l2.set.set["lang"] != "pt" {
		t.Fatalf("last good: %+v %v", status, l2.set)
	}
	if v, _ := st.Meta(panelLastGoodKey); !strings.Contains(v, "lang: pt") {
		t.Fatalf("the panel's copy: %q", v)
	}
}

// The worker takes new lists at once; a changed setting keeps the value it started with and
// the log names it as waiting for a restart.
func TestWorkerSettingsWaitForRestart(t *testing.T) {
	dir := testDir(t)
	p := filepath.Join(dir, "atualiza.yaml")
	body := "worker:\n  sources: [watch]\n  report: daily 9\nwatch:\n  - {name: pmg, current: 8.2.1, kind: github, target: proxmox/pmg-api}\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := openWorkerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	wk := &worker{st: st, now: time.Now}
	if err := wk.openConfig(p); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	next := strings.Replace(body, "daily 9", "daily 7", 1) + "  - {name: pve, current: 9.0.0, kind: github, target: proxmox/pve}\n"
	if err := os.WriteFile(p, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	wk.reload()
	if len(wk.cfg.loaded.Watches) != 2 || wk.cfg.reportHour != 9 {
		t.Fatalf("lists %d, report hour %d", len(wk.cfg.loaded.Watches), wk.cfg.reportHour)
	}
	if !strings.Contains(logs.String(), "restart to apply worker.report") {
		t.Fatalf("log: %s", logs.String())
	}
}

// auth.example.yaml is goweb's providers file as the README tells people to copy it: with
// config.example.yaml pointing panel.sign_in.providers_file at it (decision 0004:
// /config/auth.yaml), the panel loads both providers, their secrets from the variables the file
// names.
func TestAuthExampleLoads(t *testing.T) {
	dir := t.TempDir()
	a, err := os.ReadFile("auth.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	providers := filepath.Join(dir, "auth.yaml")
	if err := os.WriteFile(providers, []byte(strings.Replace(string(a), "/audit/", dir+"/", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile("config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(c)
	if !strings.Contains(text, "# providers_file: /config/auth.yaml") {
		t.Fatal("config.example.yaml does not show providers_file: /config/auth.yaml")
	}
	// the example's sign_in, swapped for the providers file
	start := strings.Index(text, "  sign_in:")
	end := strings.Index(text, "\ntargets:")
	if start < 0 || end < start {
		t.Fatal("config.example.yaml: no panel.sign_in before targets")
	}
	text = text[:start] + "  sign_in:\n    providers_file: " + providers + "\n" + text[end:]
	l, err := parseFile("config.yaml", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	env := mapEnv(map[string]string{"ATUALIZA_SECRET": fakeSecret, "ATUALIZA_AUTH_KEY": fakeAuthKey,
		"ATUALIZA_LOGIN_CLIENT_ID": "fake-client-id", "ATUALIZA_LOGIN_CLIENT_SECRET": "fake-client-secret"})
	got, err := l.panel(env)
	if err != nil {
		t.Fatalf("the providers example does not load: %v", err)
	}
	if len(got.auth.Providers) != 2 {
		t.Fatalf("providers: %d, want 2", len(got.auth.Providers))
	}
	o, ok := got.auth.Providers[1].(*auth.OIDC)
	if !ok || o.ClientID != "fake-client-id" || o.ClientSecret != "fake-client-secret" {
		t.Fatal("the sso provider's client is not the one its variables name")
	}
}
