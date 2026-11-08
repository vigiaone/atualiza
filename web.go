package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gitlab.gutocarvalho.net/open/bolha/atualiza/internal/relnotes"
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
	loc                       *time.Location
}

func loadWebConfig() (webConfig, error) {
	c := webConfig{
		listen:       env("ATUALIZA_LISTEN", ":8080"),
		baseURL:      strings.TrimRight(env("ATUALIZA_BASE_URL", ""), "/"),
		instance:     strings.TrimRight(env("ATUALIZA_INSTANCE", env("ATUALIZA_MASTODON_URL", "")), "/"),
		clientID:     env("ATUALIZA_CLIENT_ID", ""),
		clientSecret: env("ATUALIZA_CLIENT_SECRET", ""),
		secret:       []byte(env("ATUALIZA_SECRET", "")),
		dataDir:      env("ATUALIZA_DATA", "/data"),
		// the page only reads the rounds' data (mount it read-only); the access log
		// is the one thing it writes, in a directory of its own
		auditDir:   env("ATUALIZA_AUDIT_DIR", env("ATUALIZA_DATA", "/data")),
		lang:       env("ATUALIZA_LANG", "en"),
		sessionTTL: 4 * time.Hour,
	}
	for _, r := range strings.Split(env("ATUALIZA_ROLES", ""), ",") {
		if r = strings.TrimSpace(r); r != "" {
			c.roles = append(c.roles, r)
		}
	}
	var err error
	if v := env("ATUALIZA_SESSION_TTL", ""); v != "" {
		if c.sessionTTL, err = time.ParseDuration(v); err != nil || c.sessionTTL <= 0 {
			return c, fmt.Errorf("ATUALIZA_SESSION_TTL: a duration like 4h")
		}
	}
	if c.loc, err = time.LoadLocation(env("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return c, fmt.Errorf("ATUALIZA_TIMEZONE: %w", err)
	}
	switch {
	case c.baseURL == "" || c.instance == "":
		return c, errors.New("serve needs ATUALIZA_BASE_URL and ATUALIZA_INSTANCE (or ATUALIZA_MASTODON_URL)")
	case c.clientID == "" || c.clientSecret == "":
		return c, errors.New("serve needs ATUALIZA_CLIENT_ID and ATUALIZA_CLIENT_SECRET (an app on the instance, scope profile)")
	case len(c.secret) < 32:
		return c, errors.New("ATUALIZA_SECRET must have at least 32 characters")
	case len(c.roles) == 0:
		return c, errors.New("ATUALIZA_ROLES is required: the instance roles that may see the page")
	}
	if _, ok := texts[c.lang]; !ok {
		return c, fmt.Errorf("ATUALIZA_LANG: %q (en, pt)", c.lang)
	}
	return c, nil
}

type server struct {
	cfg    webConfig
	client *http.Client
	audit  *auditLog
	tmpl   *template.Template
}

func newServer(cfg webConfig) (*server, error) {
	a, err := openAudit(cfg.auditDir)
	if err != nil {
		return nil, err
	}
	t, err := template.New("").Funcs(template.FuncMap{
		"short": shortImage,
		"gname": groupName,
		// the jump as a pill by meaning (VISUAL.md): major danger, minor warn, patch ok
		"lvclass": func(level string) string {
			return map[string]string{"major": "danger", "minor": "warn", "patch": "ok", "pin": "ok"}[level]
		},
		"join": strings.Join,
	}).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &server{cfg: cfg, client: &http.Client{Timeout: 15 * time.Second}, audit: a, tmpl: t}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", publicAssets(http.FileServerFS(must(fs.Sub(assetsFS, "assets"))))))
	mux.HandleFunc("GET /login", s.handleLogin)
	mux.HandleFunc("GET /auth/callback", s.handleCallback)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /release-notes.json", relnotes.JSONHandler("atualiza", version, relnotes.MustParse(changelog)))
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// script-src/connect-src 'self' exist only for the bolha-bar the edge injects (/__bolha/bar.js
		// and its services.json, same origin); the pages themselves carry no script.
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// --- page --------------------------------------------------------------------

type row struct {
	Item
	New bool
}

type pageView struct {
	T        map[string]string
	Lang     string
	Version  string
	Account  string
	Login    bool   // no session: the sign-in page
	Error    string // error key, for the error page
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
	return s.cfg.lang
}

func (s *server) view(w http.ResponseWriter, r *http.Request) pageView {
	lang := s.language(w, r)
	return pageView{T: webTexts(lang), Lang: lang, Version: version}
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.currentSession(r)
	v := s.view(w, r)
	if !ok {
		v.Login = true
		s.render(w, http.StatusOK, v)
		return
	}
	v.Account = sess.Account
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
	for _, u := range group(rep.Items) {
		u.New = fresh[u.Image+":"+u.Tag]
		v.Behind = append(v.Behind, u)
	}
	v.Total = len(rep.Items)
	v.NBehind = len(v.Behind)
	for _, u := range v.Behind {
		if u.New {
			v.NNew++
		}
		if u.Level == "major" {
			v.NMajor++
		}
	}
	v.Behind = collapse(v.Behind)
	v.Counts = map[string]int{}
	for _, it := range rep.Items {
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

var loadMu sync.Mutex

func (s *server) load() (*Report, *State, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	b, err := os.ReadFile(filepath.Join(s.cfg.dataDir, "report.json")) // #nosec G304 -- data dir from the operator's configuration
	if err != nil {
		return nil, nil, err
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return nil, nil, err
	}
	st, err := loadState(filepath.Join(s.cfg.dataDir, "state.json"))
	if err != nil {
		return nil, nil, err
	}
	return &rep, st, nil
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

func roleAllowed(role string, allowed []string) bool {
	if role == "" {
		return false
	}
	for _, a := range allowed {
		if strings.EqualFold(role, a) {
			return true
		}
	}
	return false
}

// --- audit -------------------------------------------------------------------

type auditLog struct {
	mu sync.Mutex
	f  *os.File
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
	line, _ := json.Marshal(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339), "account": account, "role": role, "event": event, "page": page,
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.f.Write(append(line, '\n')); err != nil {
		log.Printf("audit: %v", err)
	}
}

// serve runs the web page until the process is stopped.
func serve() error {
	cfg, err := loadWebConfig()
	if err != nil {
		return err
	}
	s, err := newServer(cfg)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("atualiza %s serving on %s", version, cfg.listen)
	return srv.ListenAndServe()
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
