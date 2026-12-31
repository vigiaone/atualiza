package main

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"gitlab.gutocarvalho.net/open/base/goweb/apidocs"
	"gitlab.gutocarvalho.net/open/base/goweb/feedback"
	"gitlab.gutocarvalho.net/open/base/goweb/metrics"
	"html/template"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/probe"
	selfrelease "gitlab.gutocarvalho.net/open/base/goweb/release"
	"gitlab.gutocarvalho.net/open/vigia/atualiza/internal/relnotes"
)

//go:embed templates
var templatesFS embed.FS

// assets: style.css is the look (a copy from open/gcn/ui, never edited here), atualiza.css
// what is atualiza's own.
//
//go:embed assets
var assetsFS embed.FS

// webConfig: `atualiza serve`, the page with the last round's table, behind a
// sign-in on the instance limited to some roles.
type webConfig struct {
	listen, baseURL, instance string
	clientID, clientSecret    string
	secret                    []byte
	roles                     []string
	sessionTTL                time.Duration
	dataDir, auditDir, lang   string
	family                    string
	site, siteURL             string // who runs it, in the kicker and footer (panel.site, panel.site_url)
	monitorsFile              string // monitors added on the web (panel.monitors_file, default <audit dir>/monitors.json)
	trustedProxies            string // panel.trusted_proxies, for the API tokens' failure limit
	authDB                    string // ATUALIZA_AUTH_DB: accounts, tokens and ended sessions in a database (several replicas)
	loc                       *time.Location
	auth                      auth.Config     // from panel.sign_in (open/base/goweb)
	updates                   bool            // panel.updates.check: look up new versions of atualiza once a day
	metrics                   metrics.Config  // panel.metrics: the /metrics listener; off when empty
	feedback                  feedback.Config // panel.feedback: the links to report a problem
}

// loadWebConfigFrom builds the panel's config from get, the file's panel view
// (config_settings.go). Errors never quote a value.
func loadWebConfigFrom(get func(string) string) (webConfig, error) {
	e := func(k, def string) string {
		if v := get(k); v != "" {
			return v
		}
		return def
	}
	c := webConfig{
		listen:  e("ATUALIZA_LISTEN", ":8080"),
		dataDir: e("ATUALIZA_DATA", "/data"),
		// the page only reads the rounds' data (mount it read-only); the access log and the
		// local accounts are what it writes, in a directory of its own
		auditDir:       e("ATUALIZA_AUDIT_DIR", e("ATUALIZA_DATA", "/data")),
		lang:           e("ATUALIZA_LANG", "en"),
		family:         e("ATUALIZA_FAMILY", "gcn"),
		site:           e("ATUALIZA_SITE", "gutocarvalho.net"),
		siteURL:        e("ATUALIZA_SITE_URL", "https://gutocarvalho.net"),
		authDB:         e(authDBEnv, ""),
		trustedProxies: get("ATUALIZA_TRUSTED_PROXIES"),
		metrics:        metrics.Config{Listen: get("ATUALIZA_METRICS_LISTEN")},
		feedback:       feedbackConfig(get("ATUALIZA_FEEDBACK_SHOW"), get("ATUALIZA_FEEDBACK_URL"), get("ATUALIZA_FEEDBACK_HELP")),
		updates:        get("ATUALIZA_UPDATES_CHECK") != "false",
	}
	c.monitorsFile = e("ATUALIZA_MONITORS", filepath.Join(c.auditDir, "monitors.json"))
	var err error
	if c.auth, err = authConfig(get, c.auditDir); err != nil {
		return c, err
	}
	if c.loc, err = time.LoadLocation(e("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return c, fmt.Errorf("ATUALIZA_TIMEZONE: not a known time zone (Area/City, or UTC)")
	}
	if _, ok := texts[c.lang]; !ok {
		return c, fmt.Errorf("ATUALIZA_LANG: en or pt")
	}
	if c.family != "bolha" && c.family != "gcn" {
		return c, fmt.Errorf("ATUALIZA_FAMILY: bolha or gcn")
	}
	return c, nil
}

// authConfig is the sign-in from panel.sign_in (goweb's auth.FromEnv over the file's view, or
// its providers file): the panel's and `atualiza user`'s, so both see the same local provider,
// its id and its file.
func authConfig(getenv func(string) string, auditDir string) (auth.Config, error) {
	return auth.FromEnv("ATUALIZA", getenv, auditDir)
}

// localProvider is the first local accounts provider of a sign-in config, if it has one.
func localProvider(ac auth.Config) (*auth.Local, bool) {
	ps := ac.Providers
	if len(ps) == 0 && ac.Provider != nil {
		ps = []auth.Provider{ac.Provider}
	}
	for _, p := range ps {
		if l, ok := p.(*auth.Local); ok {
			return l, true
		}
	}
	return nil, false
}

type server struct {
	latest   *selfrelease.Checker // the latest version of the app; nil with updates.check off (goweb 0022)
	probes   *probe.Probes        // /livez, /readyz and the stop
	cfg      webConfig
	st       *Store
	client   *http.Client
	audit    *auditLog
	tmpl     *template.Template
	auth     *auth.Auth
	authKind string
	tokens   *auth.Tokens           // the API's tokens (atualiza token ...)
	close    func()                 // closes the sign-in database, if there is one
	lang     atomic.Pointer[string] // the default language from a reloaded file (liveLang)
}

func newServer(cfg webConfig) (*server, error) {
	st, err := openStore(dbPath(cfg.dataDir), false)
	if err != nil {
		return nil, err
	}
	return newServerOn(cfg, st)
}

// newServerOn is newServer on a database already open (serve opens it first: the file's last
// good copy lives there).
func newServerOn(cfg webConfig, st *Store) (*server, error) {
	a, err := openAudit(cfg.auditDir)
	if err != nil {
		if cfg.authDB == "" {
			return nil, err
		}
		a = &auditLog{} // a replica needs no folder of its own: the process log has the lines
	}
	a.echo = cfg.authDB != ""
	t, err := template.New("").Funcs(template.FuncMap{
		"short": shortImage,
		"gname": groupName,
		// the jump as a pill by meaning (VISUAL.md): major danger, minor warn, patch ok
		"lvclass": func(level string) string {
			return map[string]string{"major": "danger", "minor": "warn", "patch": "ok", "pin": "ok"}[level]
		},
		"join": strings.Join,
		// clock: a time where the schedule counts hours
		"clock": func(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01-02 15:04") },
		"list":  func(v ...string) []string { return v },
		"has":   func(list []string, v string) bool { return slices.Contains(list, v) },
	}).Funcs(apidocs.Funcs).ParseFS(templatesFS, "templates/*.html")
	if err == nil {
		t, err = t.Parse(apidocs.Template) // the API page (goweb apidocs)
	}
	if err != nil {
		return nil, err
	}
	// the page may start before the worker: bring the 0.4 files in (only once, whoever is first)
	if did, err := st.importFiles(cfg.dataDir, cfg.monitorsFile); err != nil {
		return nil, err
	} else if did != "" {
		log.Printf("%s", did)
	}
	s := &server{cfg: cfg, st: st, client: &http.Client{Timeout: 15 * time.Second}, audit: a, tmpl: t}
	s.probes = probe.New()
	s.probes.Check("database", st.db.PingContext)
	if s.cfg.family == "" {
		s.cfg.family = "gcn"
	}
	if s.cfg.monitorsFile == "" {
		s.cfg.monitorsFile = filepath.Join(s.cfg.auditDir, "monitors.json")
	}
	if s.cfg.site == "" {
		s.cfg.site, s.cfg.siteURL = "gutocarvalho.net", "https://gutocarvalho.net"
	}
	switch s.cfg.auth.Provider.(type) {
	case *auth.Local:
		s.authKind = "local"
	case *auth.OIDC:
		s.authKind = "oidc"
	default:
		s.authKind = "mastodon"
	}
	if s.tokens, err = apiTokens(s.cfg.auditDir, s.cfg.trustedProxies); err != nil {
		return nil, err
	}
	if s.close, err = signInDB(s.cfg.authDB, &s.cfg.auth, s.tokens); err != nil {
		return nil, err
	}
	if d := s.cfg.auth.DB; d != nil { // without it nobody is signed in
		s.probes.Check("sign-in database", d.SQL.PingContext)
	}
	if s.auth, err = s.newAuth(); err != nil {
		s.close()
		return nil, err
	}
	// the accounts page revokes the API tokens a local account made when it is disabled or
	// deleted, and a new account under an old name starts with none (goweb 0015)
	if l, ok := s.auth.Local(); ok {
		l.Tokens = s.tokens
	}
	return s, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	s.probes.Register(mux)                      // /livez and /readyz
	mux.Handle("GET /healthz", s.probes.Live()) // docker's healthcheck and Uptime Kuma
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", publicAssets(http.FileServerFS(must(fs.Sub(assetsFS, "assets"))))))
	s.auth.Register(mux) // /login, /auth/callback, /logout (+ /account for local accounts)
	s.monitorRoutes(mux)
	s.settingsRoutes(mux)
	s.credentialRoutes(mux)
	s.notificationRoutes(mux)
	s.sourceRoutes(mux)
	s.apiRoutes(mux)
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /release-notes.json", relnotes.JSONHandler("atualiza", version, relnotes.MustParse(changelog)))
	mux.HandleFunc("GET /release-notes", s.handleNotes)
	mux.HandleFunc("GET /api-docs", s.handleAPIDocs)
	mux.Handle("POST /api-docs", s.form(s.handleAPIDocs))
	apidocs.Register(mux)
	// recoverPanics is outside securityHeaders, so the 500 it writes carries them too
	return s.recoverPanics(securityHeaders(mux))
}

// maxForm caps every form's body before the CSRF check parses it. Handlers that take less
// keep their own, smaller limit.
const maxForm = 64 << 10

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		next.ServeHTTP(w, r)
	})
}

// form is how every POST page route is mounted: the body limit first, then the CSRF check.
func (s *server) form(h http.HandlerFunc) http.Handler { return limitBody(s.auth.CSRF(h)) }

// recoverPanics turns a panic in one request into a 500 for that request only and logs the
// stack: the translated error page, or the API's "internal" under /api/. The visitor never
// sees the panic text.
func (s *server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			slog.Error("panic", "method", r.Method, "path", r.URL.Path, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			s.panicPage(w, r)
		}()
		next.ServeHTTP(w, r)
	})
}

// panicPage answers a request whose handler panicked. If drawing the error page panics too,
// a plain 500 is the last resort.
func (s *server) panicPage(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if recover() != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		}
	}()
	if strings.HasPrefix(r.URL.Path, "/api/") {
		api.Error(w, http.StatusInternalServerError, api.CodeInternal, "")
		return
	}
	s.renderError(w, r, http.StatusInternalServerError, "internal")
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// script-src/connect-src 'self' exist only for the bolha-bar the edge injects (/__bolha/bar.js
		// and its services.json, same origin); the pages themselves carry no script.
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// --- page --------------------------------------------------------------------

type row struct {
	Item
	New bool
}

type pageView struct {
	Feedback feedback.View // where to report a problem
	T        map[string]string
	Lang     string
	Version  string
	Release  selfrelease.View // the version, the notice of a new one, where it runs
	Account  string
	Family   string
	Site     string
	SiteURL  string
	AuthKind string        // mastodon, oidc, local: the sign-in page's button and note
	Nav      string        // report, monitors, settings: the current page in the header
	Sub      string        // settings: "" (schedule), credentials, notifications
	At       bool          // the account is a fediverse handle (shown as @name)
	Local    bool          // local account: link to /account
	Admin    bool          // administrators: link to the accounts page
	CSRF     template.HTML // for the sign-out form
	Login    bool          // no session: the sign-in page
	Error    string        // error key, for the error page
	Updated  string
	Behind   []Update
	Rows     []row
	All      bool
	Notes    []string
	NoReport bool
	Counts   map[string]int
	Total    int
	NBehind  int
	NNew     int
	NMajor   int
}

const langCookie = "__Host-atualiza-lang"

// language: ?lang=, then the cookie, then the browser's languages, then ATUALIZA_LANG.
func (s *server) language(w http.ResponseWriter, r *http.Request) string {
	norm := func(v string) string {
		v = strings.ToLower(strings.TrimSpace(v))
		switch {
		case strings.HasPrefix(v, "pt"):
			return "pt"
		case strings.HasPrefix(v, "en"):
			return "en"
		}
		return ""
	}
	if l := norm(r.URL.Query().Get("lang")); l != "" {
		http.SetCookie(w, &http.Cookie{Name: langCookie, Value: l, Path: "/", MaxAge: 31536000, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		return l
	}
	if c, err := r.Cookie(langCookie); err == nil {
		if l := norm(c.Value); l != "" {
			return l
		}
	}
	for part := range strings.SplitSeq(r.Header.Get("Accept-Language"), ",") {
		if l := norm(strings.SplitN(part, ";", 2)[0]); l != "" {
			return l
		}
	}
	return s.liveLang()
}

func (s *server) view(w http.ResponseWriter, r *http.Request) pageView {
	lang := s.language(w, r)
	u, ok := s.auth.User(r)
	return pageView{T: webTexts(lang), Lang: lang, Version: version, Release: s.latest.View("atualiza", version, lang, ok && u.Level >= auth.Admin), Family: s.cfg.family,
		Feedback: s.cfg.feedback.View("atualiza", version, lang),
		Site:     s.cfg.site, SiteURL: s.cfg.siteURL, AuthKind: s.authKind}
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	u, ok := s.auth.User(r)
	v := s.view(w, r)
	if !ok {
		v.Login = true
		s.render(w, http.StatusOK, v)
		return
	}
	v.Account, v.At, v.Local, v.Nav = u.Name, u.Provider == "mastodon", u.Provider == "local", "report"
	v.Admin = u.Level >= auth.Admin
	v.CSRF = s.auth.CSRFInput(w, r)
	v.All = r.URL.Query().Get("all") == "1"
	rep, st, err := s.load()
	if err != nil {
		log.Printf("report: %v", err)
		v.NoReport = true
		s.render(w, http.StatusOK, v)
		return
	}
	fresh := st.since(st.LastReportAt)
	v.Updated = rep.At.In(s.cfg.loc).Format("2006-01-02 15:04")
	v.Notes = rep.Notes
	v.Behind, v.NBehind, v.NNew, v.NMajor = panelUpdates(rep, st)
	seen := told(rep.Items)
	v.Total = len(seen)
	v.Counts = map[string]int{}
	for _, it := range seen {
		v.Counts[it.Verdict.Status]++
		if v.All {
			v.Rows = append(v.Rows, row{it, fresh[key(it)]})
		}
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		ai, aj := actionable(v.Rows[i].Verdict.Status), actionable(v.Rows[j].Verdict.Status)
		if ai != aj {
			return ai
		}
		return v.Rows[i].Image < v.Rows[j].Image
	})
	s.render(w, http.StatusOK, v)
}

// handleNotes: what changed in each version (public, like /release-notes.json).
func (s *server) handleNotes(w http.ResponseWriter, r *http.Request) {
	v := notesView{pageView: s.view(w, r), Releases: relnotes.HTML(relnotes.MustParse(changelog))}
	v.Nav = "notes"
	if u, ok := s.auth.User(r); ok {
		v.Account, v.At, v.Local, v.Admin = u.Name, u.Provider == "mastodon", u.Provider == "local", u.Level >= auth.Admin
		v.CSRF = s.auth.CSRFInput(w, r)
	}
	s.renderPage(w, http.StatusOK, "notes.html", v)
}

// handleAPIDocs is the API page (goweb apidocs, its decision 0014): the documentation for
// everyone and, signed in at viewer or more, the person's own read tokens. Write scopes stay
// on the command line (atualiza token add ... --scope monitors:write).
func (s *server) handleAPIDocs(w http.ResponseWriter, r *http.Request) {
	v := apiView{pageView: s.view(w, r)}
	v.Nav = "api"
	if u, ok := s.auth.User(r); ok {
		v.Account, v.At, v.Local, v.Admin = u.Name, u.Provider == "mastodon", u.Provider == "local", u.Level >= auth.Admin
		v.CSRF = s.auth.CSRFInput(w, r)
	}
	T, base := v.T, cmp.Or(s.cfg.auth.BaseURL, s.cfg.baseURL)
	o := apidocs.Options{App: "atualiza", Kicker: "vigia · atualiza", BaseURL: base, Lang: v.Lang, Lede: T["api_lede"], Rule: T["api_rule"],
		Scopes: apiScopes(T),
		Examples: []apidocs.Example{
			{Title: T["api_ex_updates"], Code: "TOKEN=atualiza_…   # " + T["api_from_vault"] + "\nAPI=" + base + "/api/v1\ncurl -s -H \"Authorization: Bearer $TOKEN\" $API/updates"},
			{Title: T["api_ex_items"], Code: "curl -s -H \"Authorization: Bearer $TOKEN\" $API/items"}}}
	page, err := apidocs.New(w, r, s.auth, &auth.WebTokens{Tokens: s.tokens}, openapiDoc, o)
	if err != nil {
		log.Printf("api docs: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	v.APIPage = &page
	s.renderPage(w, http.StatusOK, "apidocs.html", v)
}

// apiScopes are the API's scopes in words: read from the page, the writes on the command line.
func apiScopes(T map[string]string) []apidocs.Def {
	return []apidocs.Def{{Name: "read", What: T["api_scope_read"]}, {Name: scopeMonitors, What: T["api_scope_monitors"]}, {Name: scopeRuns, What: T["api_scope_runs"]}}
}

type apiView struct {
	pageView
	APIPage *apidocs.Page
}

type notesView struct {
	pageView
	Releases template.HTML
}

var errNoRound = errors.New("no round yet")

func (s *server) load() (*Report, *State, error) {
	rep, ok, err := s.st.Report()
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errNoRound
	}
	st, err := s.st.State()
	if err != nil {
		return nil, nil, err
	}
	return rep, st, nil
}

func (s *server) render(w http.ResponseWriter, status int, v pageView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, "page.html", v); err != nil {
		log.Printf("template: %v", err)
	}
}

func (s *server) renderError(w http.ResponseWriter, r *http.Request, status int, key string) {
	v := s.view(w, r)
	v.Error = key
	s.render(w, status, v)
}

// --- audit -------------------------------------------------------------------

// auditLog is who signed in and who changed what: access.jsonl in the panel's folder and, with
// ATUALIZA_AUTH_DB, the process log too, the one place where several replicas' lines meet.
type auditLog struct {
	mu   sync.Mutex
	f    *os.File // nil: no folder (only with echo)
	echo bool
}

func openAudit(dir string) (*auditLog, error) {
	// dir is ATUALIZA_DATA from the operator's config, never request input.
	f, err := os.OpenFile(filepath.Join(dir, "access.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- operator-set data dir
	if err != nil {
		return nil, err
	}
	return &auditLog{f: f}, nil
}

func (a *auditLog) write(account, role, event, page string) {
	if a.echo {
		slog.Info("access", "account", account, "role", role, "event", event, "page", page)
	}
	if a.f == nil {
		return
	}
	line, _ := json.Marshal(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339), "account": account, "role": role, "event": event, "page": page,
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.f.Write(append(line, '\n')); err != nil {
		log.Printf("audit: %v", err)
	}
}

// serve runs the web page until SIGINT/SIGTERM, then lets the requests in flight finish.
func serve() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	// the database first: the file's last good copy lives there
	st, err := openStore(dbPath(env("ATUALIZA_DATA", "/data")), false)
	if err != nil {
		return err
	}
	pc, err := openPanelConfig(path, st)
	if err != nil {
		st.Close()
		return err
	}
	l, status := pc.rl.Current()
	cfg, err := l.panel(os.Getenv)
	if err != nil { // the reloader accepted it a moment ago: only a racing environment gets here
		st.Close()
		return err
	}
	startLog(path, status, l.set, "panel")
	s, err := newServerOn(cfg, st)
	if err != nil {
		st.Close()
		return err
	}
	defer s.close()
	m := s.newMetrics()
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           m.HTTP(s.routes()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go pc.rl.Run(ctx, configEvery, func(l *loadedFile) { s.applyConfig(pc, l) },
		func(err error) { log.Printf("config: %s refused, keeping the one in force: %v", path, err) })
	if cfg.updates {
		s.latest = selfrelease.New("open/vigia", "atualiza")
		go s.latest.Run(ctx)
	}
	if err := m.Start(ctx, cfg.metrics.Listen); err != nil {
		st.Close()
		return err
	}
	log.Printf("atualiza %s serving on %s", version, cfg.listen)
	if err := s.probes.Serve(ctx, srv); err != nil {
		return err
	}
	return s.st.Close()
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// publicAssets: the stylesheets hold nothing private; cache them (the URL carries the version).
func publicAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

// feedbackConfig is the file's feedback section: the links to report a problem (goweb feedback).
func feedbackConfig(show, url, help string) feedback.Config {
	on := show != "false"
	return feedback.Config{Show: &on, URL: url, Help: help}
}
