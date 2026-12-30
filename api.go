package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/metrics"
)

// The read-only API, in goweb's api style (its decision 0009), shared with cve-watch and
// updates; openapi.yaml is the contract (decision 0001 here). Every route needs a token or a
// signed-in session (RequireToken, viewer): the report says what runs where, so it is not
// public. Nothing here writes, queues or reads a secret.

//go:embed openapi.yaml
var openapiDoc []byte

// apiTokens is the API's tokens, a file next to the local accounts or the database signInDB
// gives them; the failure limit believes
// X-Forwarded-For only from trusted (panel.trusted_proxies), like the sign-in.
func apiTokens(dir, trusted string) (*auth.Tokens, error) {
	proxies, err := auth.ParseProxies(trusted)
	if err != nil {
		return nil, fmt.Errorf("ATUALIZA_TRUSTED_PROXIES: %w", err)
	}
	return &auth.Tokens{Path: filepath.Join(dir, "tokens.json"), Prefix: "atualiza", TrustedProxies: proxies}, nil
}

func (s *server) apiRoutes(mux *http.ServeMux) *api.Router {
	guard := func(h http.Handler) http.Handler { return s.auth.RequireToken(s.tokens, auth.Viewer, h) }
	r := api.NewRouter(mux, guard)
	r.Handle("GET /items", guard(http.HandlerFunc(s.apiItems)))
	r.Handle("GET /updates", guard(http.HandlerFunc(s.apiUpdates)))
	r.Handle("GET /monitors", guard(http.HandlerFunc(s.apiMonitors)))
	r.Handle("GET /runs", guard(http.HandlerFunc(s.apiRuns)))
	r.Handle("GET /health", guard(http.HandlerFunc(s.apiHealth)))
	s.writeRoutes(r, guard)
	if err := r.ServeSpec(openapiDoc); err != nil {
		panic(err) // the embedded document is checked by the tests
	}
	return r
}

func (s *server) apiFail(w http.ResponseWriter, what string, err error) {
	log.Printf("api %s: %v", what, err)
	api.Error(w, http.StatusInternalServerError, api.CodeInternal, "")
}

// apiReport loads the last round; false when there is none yet (answered 503).
func (s *server) apiReport(w http.ResponseWriter) (*Report, *State, bool) {
	rep, st, err := s.load()
	if errors.Is(err, errNoRound) {
		api.Error(w, http.StatusServiceUnavailable, api.CodeUnavailable, "no round has run yet")
		return nil, nil, false
	}
	if err != nil {
		s.apiFail(w, "report", err)
		return nil, nil, false
	}
	return rep, st, true
}

var (
	apiStatuses = []string{StOK, StBehind, StLatestOnly, StFloating, StLatest, StDigest, StCustom, StCustomBehind, StLocal, StUnknown}
	apiSources  = []string{"k8s", "ssh", "watch", "web", "kube"}
	apiLevels   = []string{"patch", "minor", "major", "pin"}
	apiText     = regexp.MustCompile(`^[\x20-\x7e]{0,200}$`)
)

func oneOf(v string, list []string) bool {
	if v == "" {
		return true
	}
	for _, x := range list {
		if strings.EqualFold(v, x) {
			return true
		}
	}
	return false
}

type apiItem struct {
	Image      string `json:"image"`
	Tag        string `json:"tag"`
	Status     string `json:"status"`
	Latest     string `json:"latest,omitempty"`
	Level      string `json:"level,omitempty"`
	Pin        string `json:"pin,omitempty"`
	Source     string `json:"source"`
	Where      string `json:"where"`
	Namespace  string `json:"namespace,omitempty"`
	Container  string `json:"container,omitempty"`
	Compose    string `json:"compose,omitempty"`
	Data       string `json:"data,omitempty"`
	Infra      bool   `json:"infra,omitempty"`
	Quiet      bool   `json:"quiet,omitempty"`
	Actionable bool   `json:"actionable"`
	New        bool   `json:"new"`
}

// GET /api/v1/items?status=&level=&source=&where=&image=&actionable=1&quiet=1&new=1&limit=&offset=:
// every image of the last round, one per place it runs.
func (s *server) apiItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status, level, source := q.Get("status"), q.Get("level"), q.Get("source")
	where, image := q.Get("where"), q.Get("image")
	page, err := api.ParsePage(r)
	if err != nil || !oneOf(status, apiStatuses) || !oneOf(level, apiLevels) || !oneOf(source, apiSources) ||
		!apiText.MatchString(where) || !apiText.MatchString(image) ||
		!oneOf(q.Get("actionable"), []string{"1"}) || !oneOf(q.Get("quiet"), []string{"1"}) || !oneOf(q.Get("new"), []string{"1"}) {
		api.Error(w, http.StatusBadRequest, api.CodeBadParameter, "status, level and source from the documented lists; where and image up to 200 printable characters; actionable=1, new=1, quiet=1; limit 1-200")
		return
	}
	rep, st, ok := s.apiReport(w)
	if !ok {
		return
	}
	fresh := st.since(st.LastReportAt)
	all := []apiItem{}
	for _, it := range rep.Items {
		v := apiItem{Image: it.Image, Tag: it.Tag, Status: it.Verdict.Status, Latest: it.Verdict.Latest,
			Level: it.Verdict.Level, Pin: it.Verdict.Pin, Source: it.Source, Where: it.Where, Namespace: it.Namespace,
			Container: it.Container, Compose: it.Compose, Data: it.Data, Infra: it.Infra, Quiet: it.Quiet,
			Actionable: actionable(it.Verdict.Status) && !it.Quiet, New: fresh[key(it)]}
		switch {
		case status != "" && !strings.EqualFold(v.Status, status),
			level != "" && v.Level != level,
			source != "" && v.Source != source,
			where != "" && !strings.Contains(v.Where, where),
			image != "" && !strings.Contains(v.Image, image),
			q.Get("actionable") == "1" && !v.Actionable,
			q.Get("quiet") == "1" && !v.Quiet,
			q.Get("new") == "1" && !v.New:
			continue
		}
		all = append(all, v)
	}
	window, list := api.Window(all, page)
	api.JSON(w, http.StatusOK, struct {
		Version string  `json:"version"`
		RoundAt *string `json:"round_at"`
		api.List
		Items []apiItem `json:"items"`
	}{version, api.Time(rep.At), list, window})
}

type apiUpdate struct {
	Image  string   `json:"image"`
	Tag    string   `json:"tag"`
	Latest string   `json:"latest"`
	Status string   `json:"status"`
	Level  string   `json:"level,omitempty"`
	Pin    string   `json:"pin,omitempty"`
	Data   bool     `json:"data"`
	New    bool     `json:"new"`
	Where  []string `json:"where"`
	From   []string `json:"sources"`
}

// GET /api/v1/updates: what the report page shows, one line per image:tag that needs action,
// with every place it runs; major first.
func (s *server) apiUpdates(w http.ResponseWriter, r *http.Request) {
	rep, st, ok := s.apiReport(w)
	if !ok {
		return
	}
	fresh := st.since(st.LastReportAt)
	out := []apiUpdate{}
	for _, u := range group(rep.Items) {
		where, from := u.Where, u.From
		if where == nil {
			where = []string{}
		}
		if from == nil {
			from = []string{}
		}
		out = append(out, apiUpdate{Image: u.Image, Tag: u.Tag, Latest: u.Latest, Status: u.Status, Level: u.Level,
			Pin: u.Pin, Data: u.Data, New: fresh[u.Image+":"+u.Tag], Where: where, From: from})
	}
	notes := rep.Notes
	if notes == nil {
		notes = []string{}
	}
	api.JSON(w, http.StatusOK, struct {
		Version string      `json:"version"`
		RoundAt *string     `json:"round_at"`
		Images  int         `json:"images"`
		Notes   []string    `json:"notes"`
		Updates []apiUpdate `json:"updates"`
	}{version, api.Time(rep.At), len(told(rep.Items)), notes, out})
}

type apiMonitor struct {
	ID      string  `json:"id"`
	Type    string  `json:"type"`
	Pattern string  `json:"pattern,omitempty"`
	Name    string  `json:"name,omitempty"`
	Kind    string  `json:"kind"`
	Build   string  `json:"build,omitempty"`
	Target  string  `json:"target,omitempty"`
	Current string  `json:"current,omitempty"`
	Note    string  `json:"note,omitempty"`
	Paused  bool    `json:"paused"`
	Author  string  `json:"author"`
	Created *string `json:"created_at"`
}

// GET /api/v1/monitors: the rules and projects added on the page.
func (s *server) apiMonitors(w http.ResponseWriter, r *http.Request) {
	ms, err := s.st.Monitors()
	if err != nil {
		s.apiFail(w, "monitors", err)
		return
	}
	out := []apiMonitor{}
	full := s.fullRead(r)
	for _, m := range ms {
		out = append(out, apiMonitorOf(m, full))
	}
	api.JSON(w, http.StatusOK, struct {
		Version  string       `json:"version"`
		Monitors []apiMonitor `json:"monitors"`
	}{version, out})
}

type apiRun struct {
	ID         int64   `json:"id"`
	Kind       string  `json:"kind"`
	State      string  `json:"state"`
	Attempts   int     `json:"attempts"`
	By         string  `json:"created_by"`
	RunAt      *string `json:"run_at"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	Result     string  `json:"result,omitempty"`
}

// GET /api/v1/runs?limit=: the worker's latest jobs, newest first (at most 200).
func (s *server) apiRuns(w http.ResponseWriter, r *http.Request) {
	page, err := api.ParsePage(r)
	if err != nil || page.Offset != 0 {
		api.Error(w, http.StatusBadRequest, api.CodeBadParameter, "limit 1-200 (no offset: the latest jobs only)")
		return
	}
	js, err := s.st.Jobs(page.Limit)
	if err != nil {
		s.apiFail(w, "runs", err)
		return
	}
	out := []apiRun{}
	for _, j := range js {
		out = append(out, apiRun{ID: j.ID, Kind: j.Kind, State: j.State, Attempts: j.Attempts, By: j.CreatedBy,
			RunAt: api.Time(j.RunAt), StartedAt: api.Time(j.StartedAt), FinishedAt: api.Time(j.FinishedAt), Result: j.Result})
	}
	api.JSON(w, http.StatusOK, struct {
		Version string   `json:"version"`
		Runs    []apiRun `json:"runs"`
	}{version, out})
}

// GET /api/v1/health: the worker is alive, and the last round is recent (two missed hourly
// slots, or the schedule's own interval doubled).
func (s *server) apiHealth(w http.ResponseWriter, r *http.Request) {
	api.WriteHealth(w, s.health(r.Context()))
}

// newMetrics is what /metrics shows (goweb metrics): the requests and the health's checks.
func (s *server) newMetrics() *metrics.Registry {
	m := metrics.New("atualiza", version)
	m.Health(s.health)
	return m
}

// health is the answer of /api/v1/health, read by /metrics too.
func (s *server) health(_ context.Context) api.Health {
	now := time.Now()
	h := api.Health{App: "atualiza", Version: version, Checks: map[string]api.Check{}}
	seen, err := s.st.WorkerLastSeen()
	switch {
	case err != nil:
		log.Printf("api health: %v", err)
		h.Checks["worker"] = api.Check{Status: api.StatusDown, Detail: "the database does not answer"}
	case seen.IsZero():
		h.Checks["worker"] = api.Check{Status: api.StatusDegraded, Detail: "the worker has never run"}
	case now.Sub(seen) > workerAlive:
		h.Checks["worker"] = api.Check{Status: api.StatusDegraded, Detail: "the worker is not running", At: api.Time(seen)}
	default:
		h.Checks["worker"] = api.Check{Status: api.StatusOK, At: api.Time(seen)}
	}
	last, err := s.st.LastRound()
	sc, _ := s.schedule()
	late := 2 * time.Duration(max(sc.EveryHours, 1)) * time.Hour
	switch {
	case err != nil:
		h.Checks["last_round"] = api.Check{Status: api.StatusDown, Detail: "the database does not answer"}
	case last.IsZero():
		h.Checks["last_round"] = api.Check{Status: api.StatusDegraded, Detail: "no round has run yet"}
	case now.Sub(last) > late:
		h.Checks["last_round"] = api.Check{Status: api.StatusDegraded, Detail: "the last round is late", At: api.Time(last)}
	default:
		h.Checks["last_round"] = api.Check{Status: api.StatusOK, At: api.Time(last)}
	}
	// the config file (ATUALIZA_CONFIG): a refused one keeps the lists in force, so it degrades
	if f, ok, err := s.st.FilesSeen(); err == nil && ok && f.Path != "" {
		switch {
		case f.Error != "":
			h.Checks["config"] = api.Check{Status: api.StatusDegraded, Detail: "the config file was refused: the last accepted one is in use", At: timeOr(f.ErrorAt)}
		case f.FromLastGood:
			h.Checks["config"] = api.Check{Status: api.StatusDegraded, Detail: "running on the last accepted copy of the config file"}
		default:
			h.Checks["config"] = api.Check{Status: api.StatusOK, At: timeOr(f.LoadedAt)}
		}
	}
	return h
}

// timeOr: api.Time of t, nil for none.
func timeOr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return api.Time(*t)
}
