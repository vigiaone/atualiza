package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

// The monitors page: everyone signed in sees what is watched; editors add, test, pause
// and remove the monitors that came from the web. The rules and watch files (when the
// page can read them) are listed too, read-only: they stay the operator's.

type monitorRow struct {
	Monitor
	Line    string
	Origin  string // file | web
	FileIdx int    // file rows: their number, for /monitors?view=N
	Latest  string // web software with a fixed version: the newer one the last round found
}

// monitorForm keeps what was typed, to show it again after a test or an error.
type monitorForm struct {
	Type, Pattern, Kind, Build, Target, Name, Provider, Repo, Mode, Version, JSONURL, JSONField, Note string

	viewing bool // GET ?view=N: show file monitor N
	viewIdx int
	model   bool // ...in the editable form, as a model
}

type testResult struct {
	Current, Latest, Level, Status, Source string
	Tags                                   int
	Err                                    string
}

type monitorsView struct {
	pageView
	Editor bool
	Rows   []monitorRow
	Form   monitorForm
	Test   *testResult
	Line   string // the line the form makes, after a test
	Msg    string
	Err    string
	// View: a file monitor shown in the form, read-only (?view=N); ViewIdx is N.
	// "Use as a model" (?view=N&model=1) shows it in the editable form instead.
	View    bool
	ViewIdx int
	Model   bool
	Kinds   []string // the image form's "compare with" options
}

func (s *server) monitorRoutes(mux *http.ServeMux) {
	mux.Handle("GET /monitors", s.auth.Require(auth.Viewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg := ""
		if d := r.URL.Query().Get("done"); d == "added" || d == "paused" || d == "resumed" || d == "removed" || d == "updated" {
			msg = "mon_m_" + d
		}
		f := monitorForm{Type: "image", Kind: "github", Mode: "fixed", Provider: "github"}
		if q := r.URL.Query().Get("view"); q != "" {
			n, err := strconv.Atoi(q)
			if err != nil || n < 0 {
				http.NotFound(w, r)
				return
			}
			f.viewing, f.viewIdx, f.model = true, n, r.URL.Query().Get("model") == "1"
		}
		s.renderMonitors(w, r, http.StatusOK, f, nil, "", msg, "")
	})))
	mux.Handle("POST /monitors", s.auth.Require(auth.Editor, s.form(s.handleMonitorPost)))
	mux.Handle("POST /monitors/{id}/{action}", s.auth.Require(auth.Editor, s.form(s.handleMonitorAction)))
}

func (s *server) renderMonitors(w http.ResponseWriter, r *http.Request, status int, f monitorForm, t *testResult, line, msg, errKey string) {
	u, _ := s.auth.User(r)
	v := monitorsView{pageView: s.view(w, r), Editor: u.Level >= auth.Editor, Form: f, Test: t, Line: line, Msg: msg, Err: errKey,
		Kinds: []string{"github", "hub", "gitea", "gitlab", "build", "latest-only", "ignore"}}
	v.Account, v.At, v.Local, v.Nav = u.Name, u.Provider == "mastodon", u.Provider == "local", "monitors"
	v.Admin = u.Level >= auth.Admin
	v.CSRF = s.auth.CSRFInput(w, r)
	files := s.fileLists()
	fileN := 0
	for _, ff := range []struct {
		lines []string
		kind  string
	}{{files.RuleLines, "image"}, {files.WatchLines, "project"}} {
		for _, l := range ff.lines {
			v.Rows = append(v.Rows, monitorRow{Monitor: Monitor{Type: ff.kind}, Line: strings.Join(strings.Fields(l), "   "), Origin: "file", FileIdx: fileN})
			fileN++
		}
	}
	ms, err := s.st.Monitors()
	if err != nil {
		log.Printf("monitors: %v", err)
	}
	newer := s.newerVersions()
	for _, m := range ms {
		row := monitorRow{Monitor: m, Line: m.Line(), Origin: "web"}
		if m.Type == "project" && !strings.HasPrefix(m.Current, "json:") {
			row.Latest = newer[m.Name]
		}
		v.Rows = append(v.Rows, row)
	}
	if f.viewing {
		found := false
		for _, row := range v.Rows {
			if row.Origin == "file" && row.FileIdx == f.viewIdx {
				lf, ok := lineForm(row.Line, row.Type)
				if !ok {
					break
				}
				found = true
				if !v.Editor { // the JSON address may carry a token: viewers see the host
					lf.JSONURL = redactURL(lf.JSONURL)
				}
				v.Form, v.ViewIdx = lf, f.viewIdx
				v.Model = f.model && v.Editor
				v.View = !v.Model
				if v.View && lf.Kind == "custom" {
					v.Kinds = append(v.Kinds, "custom")
				}
			}
		}
		if !found {
			http.NotFound(w, r)
			return
		}
	}
	if !v.Editor {
		// a JSON version address may carry a token in its path or query: viewers see the host
		for i := range v.Rows {
			v.Rows[i].Line = redactJSON(v.Rows[i].Line)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, "monitors.html", v); err != nil {
		log.Printf("template: %v", err)
	}
}

// formMonitor turns the form into a monitor.
func formMonitor(r *http.Request) (Monitor, monitorForm, error) {
	g := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	f := monitorForm{Type: g("type"), Pattern: g("pattern"), Kind: g("kind"), Build: g("build"), Target: g("target"),
		Name: g("name"), Provider: g("provider"), Repo: g("repo"), Mode: g("mode"), Version: g("version"),
		JSONURL: g("json_url"), JSONField: g("json_field"), Note: g("note")}
	m := Monitor{Type: f.Type, Note: f.Note}
	var err error
	switch f.Type {
	case "image":
		m.Pattern, m.Kind = f.Pattern, f.Kind
		src := f.Kind
		if f.Kind == "build" {
			m.Build, src = f.Build, f.Build
		}
		if f.Kind != "latest-only" && f.Kind != "ignore" {
			m.Target, err = upstreamTarget(src, f.Target)
		}
	case "project":
		m.Name, m.Kind = f.Name, f.Provider
		if m.Target, err = upstreamTarget(f.Provider, f.Repo); err == nil {
			if f.Mode == "json" {
				m.Current = "json:" + f.JSONURL + "#" + f.JSONField
			} else {
				m.Current = f.Version
			}
		}
	default:
		err = errMonitor
	}
	if err == nil {
		err = m.validate()
	}
	return m, f, err
}

// upstreamTarget accepts what people paste (a repository URL) or the short form, and
// returns the target the rules use: owner/repo (github, hub) or base-url|owner/repo.
func upstreamTarget(kind, in string) (string, error) {
	in = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(in), "/"), ".git")
	if in == "" {
		return "", errMonitor
	}
	if !strings.Contains(in, "://") {
		if kind == "gitea" || kind == "gitlab" {
			return "", fmt.Errorf("%w: paste the repository URL", errMonitor)
		}
		return in, nil
	}
	u, err := url.Parse(in)
	if err != nil || u.Host == "" {
		return "", errMonitor
	}
	path := strings.Trim(u.Path, "/")
	switch kind {
	case "github":
		if u.Host != "github.com" || strings.Count(path, "/") != 1 {
			return "", fmt.Errorf("%w: a github.com/owner/repo URL", errMonitor)
		}
		return path, nil
	case "hub":
		p := strings.TrimPrefix(strings.TrimPrefix(path, "r/"), "_/")
		return p, nil
	case "gitea", "gitlab":
		if path == "" {
			return "", errMonitor
		}
		return u.Scheme + "://" + u.Host + "|" + path, nil
	}
	return "", errMonitor
}

func (s *server) handleMonitorPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	m, f, err := formMonitor(r)
	if err != nil {
		s.renderMonitors(w, r, http.StatusBadRequest, f, nil, "", "", "mon_e_invalid")
		return
	}
	if r.PostFormValue("do") == "test" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		t := s.testMonitor(ctx, m)
		s.renderMonitors(w, r, http.StatusOK, f, &t, m.Line(), "", "")
		return
	}
	u, _ := s.auth.User(r)
	m.ID, m.Author, m.Created = newMonitorID(), u.ID, time.Now().UTC()
	err = s.st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		if len(ms) >= maxMonitors {
			return nil, errTooMany
		}
		if err := conflict(ms, m, s.fileLists()); err != nil {
			return nil, err
		}
		return append(ms, m), nil
	})
	if errors.Is(err, errDuplicate) {
		s.renderMonitors(w, r, http.StatusConflict, f, nil, "", "", "mon_e_duplicate")
		return
	}
	if errors.Is(err, errFileTaken) {
		s.renderMonitors(w, r, http.StatusConflict, f, nil, "", "", "mon_e_file")
		return
	}
	if err != nil {
		log.Printf("monitors: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	s.audit.write(u.ID, u.Level.String(), "monitor-add", m.ID+" "+redactJSON(m.Line()))
	http.Redirect(w, r, "/monitors?done=added", http.StatusSeeOther)
}

// maxMonitors caps the web monitors (page and API together).
const maxMonitors = 500

var (
	errTooMany   = errors.New("too many monitors")
	errDuplicate = errors.New("duplicate")
	errNoLatest  = errors.New("no newer version known")
)

// newerVersions: for software added on the page, the newer version the last round found
// (name -> version), only where it is behind.
func (s *server) newerVersions() map[string]string {
	out := map[string]string{}
	rep, ok, err := s.st.Report()
	if err != nil || !ok {
		return out
	}
	for _, it := range rep.Items {
		if it.Source == "web" && actionable(it.Verdict.Status) && it.Verdict.Latest != "" && it.Verdict.Latest != "?" {
			out[it.Image] = it.Verdict.Latest
		}
	}
	return out
}

func (s *server) handleMonitorAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if action != "pause" && action != "resume" && action != "remove" && action != "updated" {
		http.NotFound(w, r)
		return
	}
	var line string
	found := false
	err := s.st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		found = false // may run again (UpdateMonitors)
		out := ms[:0]
		for _, m := range ms {
			if m.ID == id {
				found, line = true, m.Line()
				switch action {
				case "pause":
					m.Paused = true
				case "resume":
					m.Paused = false
				case "remove":
					continue
				case "updated":
					// "I updated": the version in use becomes the newer one the last round found
					latest := s.newerVersions()[m.Name]
					if m.Type != "project" || strings.HasPrefix(m.Current, "json:") || latest == "" || !tagCharsRE.MatchString(latest) {
						return nil, errNoLatest
					}
					m.Current = latest
					line = m.Line()
				}
			}
			out = append(out, m)
		}
		return out, nil
	})
	if errors.Is(err, errNoLatest) {
		s.renderMonitors(w, r, http.StatusConflict, monitorForm{Type: "image", Kind: "github", Mode: "fixed", Provider: "github"}, nil, "", "", "mon_e_no_latest")
		return
	}
	if err != nil {
		log.Printf("monitors: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	u, _ := s.auth.User(r)
	s.audit.write(u.ID, u.Level.String(), "monitor-"+action, id+" "+redactJSON(line))
	done := map[string]string{"pause": "paused", "resume": "resumed", "remove": "removed", "updated": "updated"}[action]
	http.Redirect(w, r, "/monitors?done="+done, http.StatusSeeOther)
}

// testMonitor asks upstream now, with nothing kept: the same calls the next round makes,
// through the public-only client.
func (s *server) testMonitor(ctx context.Context, m Monitor) testResult {
	up := &Upstream{HTTP: publicClient(15 * time.Second), UserAgent: "atualiza/" + version,
		Hub: "https://hub.docker.com", GitHub: "https://api.github.com"}
	if testUpstream != nil {
		testUpstream(up)
	}
	var t testResult
	switch m.Type {
	case "image":
		r := m.rule()
		switch r.Kind {
		case "latest-only", "ignore":
			t.Status = r.Kind
			return t
		}
		kind := r.Kind
		if kind == "build" {
			kind = r.Build
		}
		t.Source = kind + " " + r.Target
		tags, err := up.Tags(ctx, kind, r.Target)
		if err != nil {
			t.Err = shortErr(err)
			return t
		}
		t.Tags, t.Latest = len(tags), newestStable(tags)
	case "project":
		w := m.watch()
		t.Source = w.Kind + " " + w.Target
		hc := up.HTTP
		cur, err := w.current(ctx, hc, up.UserAgent)
		if err != nil {
			t.Err = shortErr(err)
			return t
		}
		t.Current = cur
		v := up.checkWatch(ctx, Rule{Pattern: w.Name, Kind: w.Kind, Target: w.Target}, cur)
		t.Status, t.Latest, t.Level = v.Status, v.Latest, v.Level
	}
	return t
}

// testUpstream lets tests point the test button at fake upstreams.
var testUpstream func(*Upstream)

// shortErr: a reason for the page, without internal addresses or bodies.
func shortErr(err error) string {
	switch {
	case errors.Is(err, errNotFound):
		return "not found"
	case strings.Contains(err.Error(), "not a public address"):
		return "not a public address"
	case strings.Contains(err.Error(), "status "):
		i := strings.Index(err.Error(), "status ")
		return err.Error()[i:]
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "no answer"
}

// redactJSON keeps only the scheme and host of json:URL#field sources in a line.
func redactJSON(line string) string {
	f := strings.Fields(line)
	for i, x := range f {
		f[i] = redactCurrent(x)
	}
	return strings.Join(f, "   ")
}

// redactCurrent keeps only the scheme and host of a json:URL#field version source; any other
// value is returned as it is.
func redactCurrent(x string) string {
	spec, ok := strings.CutPrefix(x, "json:")
	if !ok {
		return x
	}
	u, field, _ := strings.Cut(spec, "#")
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return "json:" + p.Scheme + "://" + p.Host + "/…#" + field
	}
	return "json:…"
}

// lineForm turns a line of the rules or watch file into the form that would make it.
func lineForm(line, typ string) (monitorForm, bool) {
	// base|owner/repo (gitea, gitlab) is pasted as a repository URL in the form
	asURL := func(kind, target string) string {
		if base, repo, ok := strings.Cut(target, "|"); ok && (kind == "gitea" || kind == "gitlab") {
			return strings.TrimRight(base, "/") + "/" + repo
		}
		return target
	}
	switch typ {
	case "image":
		rs, err := parseRulesString(line)
		if err != nil || len(rs) != 1 {
			return monitorForm{}, false
		}
		r := rs[0]
		src := r.Kind
		if r.Kind == "build" {
			src = r.Build
		}
		return monitorForm{Type: "image", Pattern: r.Pattern, Kind: r.Kind, Build: r.Build, Target: asURL(src, r.Target), Mode: "fixed", Provider: "github"}, true
	case "project":
		ws, err := parseWatch(strings.NewReader(line))
		if err != nil || len(ws) != 1 {
			return monitorForm{}, false
		}
		w := ws[0]
		f := monitorForm{Type: "project", Name: w.Name, Provider: w.Kind, Repo: asURL(w.Kind, w.Target), Mode: "fixed", Version: w.Current, Kind: "github"}
		if spec, ok := strings.CutPrefix(w.Current, "json:"); ok {
			f.Mode, f.Version = "json", ""
			f.JSONURL, f.JSONField, _ = strings.Cut(spec, "#")
		}
		return f, true
	}
	return monitorForm{}, false
}

// redactURL keeps the scheme and host of an address.
func redactURL(raw string) string {
	if raw == "" {
		return ""
	}
	if p, err := url.Parse(raw); err == nil && p.Host != "" {
		return p.Scheme + "://" + p.Host + "/…"
	}
	return "…"
}
