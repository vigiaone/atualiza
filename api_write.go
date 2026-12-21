package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
)

// The write API (decision 0004): web monitors made through the API (and so by the CLI and the
// MCP server, which use it) and "run now". Writes need a Bearer token with the route's scope,
// never a browser session (goweb RequireScope: the API has no CSRF). A monitor made here is a
// web monitor like the page's: the same checks (validate, conflict), the same anonymous
// lookups, stored with who (token:<name>). What the config file sets is read-only: 409
// managed_by_file.

const (
	scopeMonitors = "monitors:write"
	scopeRuns     = "runs:write"
	maxBody       = 16 << 10
)

// writeRoutes registers the write routes, and the reads that go with them, on the API's router.
func (s *server) writeRoutes(r *api.Router, read func(http.Handler) http.Handler) {
	need := func(scope string, h http.HandlerFunc) http.Handler { return s.auth.RequireScope(s.tokens, scope, h) }
	r.Handle("GET /monitors/{id}", read(http.HandlerFunc(s.apiMonitor)))
	r.Handle("GET /config", read(http.HandlerFunc(s.apiConfig)))
	r.Handle("POST /monitors", need(scopeMonitors, s.apiMonitorCreate))
	r.Handle("PUT /monitors/{id}", need(scopeMonitors, s.apiMonitorPut))
	r.Handle("DELETE /monitors/{id}", need(scopeMonitors, s.apiMonitorDelete))
	r.Handle("POST /runs", need(scopeRuns, s.apiRunNow))
}

// fullRead: a JSON version address may carry a token in its path or query. Editors on the
// page see it whole, viewers see the host; on the API, a token that may write monitors sees
// it whole (so what it reads, it can write back), any other reader sees the host.
func (s *server) fullRead(r *http.Request) bool {
	if tok, ok := auth.TokenFrom(r); ok {
		return s.tokens.Has(tok, scopeMonitors)
	}
	u, ok := s.auth.User(r)
	return ok && u.Level >= auth.Editor
}

func apiMonitorOf(m Monitor, full bool) apiMonitor {
	cur := m.Current
	if !full {
		cur = redactCurrent(cur)
	}
	return apiMonitor{ID: m.ID, Type: m.Type, Pattern: m.Pattern, Name: m.Name, Kind: m.Kind, Build: m.Build,
		Target: m.Target, Current: cur, Note: m.Note, Paused: m.Paused, Author: m.Author, Created: api.Time(m.Created)}
}

// monitorBody is what POST and PUT take. Unknown fields are refused. target takes the rules'
// form (owner/repo, or https://host|owner/repo) or a repository URL, as the page does.
type monitorBody struct {
	Type    string `json:"type"`
	Pattern string `json:"pattern"`
	Kind    string `json:"kind"`
	Build   string `json:"build"`
	Target  string `json:"target"`
	Name    string `json:"name"`
	Current string `json:"current"`
	Note    string `json:"note"`
	Paused  bool   `json:"paused"`
}

// monitor turns the body into a monitor and checks it as the page does; the error names the
// field when it can.
func (b monitorBody) monitor() (Monitor, error) {
	m := Monitor{Type: b.Type, Pattern: b.Pattern, Kind: b.Kind, Build: b.Build, Target: b.Target, Name: b.Name,
		Current: b.Current, Note: b.Note, Paused: b.Paused}
	src := m.Kind
	if m.Kind == "build" {
		src = m.Build
	}
	if strings.Contains(m.Target, "://") && !strings.Contains(m.Target, "|") {
		t, err := upstreamTarget(src, m.Target)
		if err != nil {
			return m, err
		}
		m.Target = t
	}
	return m, m.validate()
}

// decodeBody reads exactly one JSON object with known fields only into v (capped); false
// means the answer was written. A null, an array, junk after the object: all refused.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil || len(raw) == 0 || raw[0] != '{' {
		api.Error(w, http.StatusBadRequest, api.CodeBadParameter, "the body must be one JSON object with known fields only")
		return false
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		api.Error(w, http.StatusBadRequest, api.CodeBadParameter, "one JSON object only")
		return false
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(v); err != nil {
		api.Error(w, http.StatusBadRequest, api.CodeBadParameter, "the body must be one JSON object with known fields only")
		return false
	}
	return true
}

func invalid(w http.ResponseWriter, err error) {
	msg := "the monitor did not pass the checks"
	if _, detail, ok := strings.Cut(err.Error(), errMonitor.Error()+": "); ok && len(detail) < 200 {
		msg += ": " + detail
	}
	api.Fail(w, http.StatusUnprocessableEntity, api.Problem{Error: api.CodeInvalid, Message: msg})
}

// who is the token that wrote, as the page shows an author.
func who(r *http.Request) string {
	if tok, ok := auth.TokenFrom(r); ok {
		return "token:" + tok.Name
	}
	return "token"
}

// writeErr answers the errors a monitor change can end with; false when err is nil.
func (s *server) writeErr(w http.ResponseWriter, what string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errFileTaken):
		api.ManagedByFile(w, "this "+what)
	case errors.Is(err, errDuplicate):
		api.Error(w, http.StatusConflict, "name_taken", "a web monitor with this name (project) or pattern (image) already exists")
	case errors.Is(err, errTooMany):
		api.Error(w, http.StatusConflict, "too_many", "500 web monitors at most")
	case errors.Is(err, errNoMonitor):
		api.Error(w, http.StatusNotFound, api.CodeNotFound, "no such monitor")
	case errors.Is(err, errMonitor):
		invalid(w, err)
	default:
		s.apiFail(w, what, err)
	}
	return true
}

var errNoMonitor = errors.New("no such monitor")

// GET /api/v1/monitors/{id}
func (s *server) apiMonitor(w http.ResponseWriter, r *http.Request) {
	ms, err := s.st.Monitors()
	if err != nil {
		s.apiFail(w, "monitor", err)
		return
	}
	for _, m := range ms {
		if m.ID == r.PathValue("id") {
			api.JSON(w, http.StatusOK, map[string]any{"version": version, "monitor": apiMonitorOf(m, s.fullRead(r))})
			return
		}
	}
	api.Error(w, http.StatusNotFound, api.CodeNotFound, "no such monitor")
}

// POST /api/v1/monitors: a new web monitor (201).
func (s *server) apiMonitorCreate(w http.ResponseWriter, r *http.Request) {
	var b monitorBody
	if !decodeBody(w, r, &b) {
		return
	}
	m, err := b.monitor()
	if s.writeErr(w, "monitor", err) {
		return
	}
	m.ID, m.Author, m.Created = newMonitorID(), who(r), time.Now().UTC()
	err = s.st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		if len(ms) >= maxMonitors {
			return nil, errTooMany
		}
		if err := conflict(ms, m, s.fileLists()); err != nil {
			return nil, err
		}
		return append(ms, m), nil
	})
	if s.writeErr(w, "monitor", err) {
		return
	}
	s.audit.write(m.Author, "api", "monitor-add", m.ID+" "+redactJSON(m.Line()))
	log.Printf("monitor: %s added by %q (api)", m.ID, m.Author)
	api.JSON(w, http.StatusCreated, map[string]any{"version": version, "monitor": apiMonitorOf(m, true)})
}

// PUT /api/v1/monitors/{id}: replaces a web monitor's settings, paused included (200). The
// id and the type do not change; author and creation time are kept. A current that is the
// shortened address a reader without monitors:write gets back keeps the stored one.
func (s *server) apiMonitorPut(w http.ResponseWriter, r *http.Request) {
	var b monitorBody
	if !decodeBody(w, r, &b) {
		return
	}
	id := r.PathValue("id")
	var out Monitor
	err := s.st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		for i, cur := range ms {
			if cur.ID != id {
				continue
			}
			if b.Type != cur.Type {
				return nil, errType
			}
			if b.Current != cur.Current && b.Current == redactCurrent(cur.Current) {
				b.Current = cur.Current
			}
			m, err := b.monitor()
			if err != nil {
				return nil, err
			}
			m.ID, m.Author, m.Created = cur.ID, cur.Author, cur.Created
			if err := conflict(ms, m, s.fileLists()); err != nil {
				return nil, err
			}
			ms[i], out = m, m
			return ms, nil
		}
		return nil, errNoMonitor
	})
	if errors.Is(err, errType) {
		api.Error(w, http.StatusUnprocessableEntity, api.CodeInvalid, "the type cannot change: remove the monitor and add a new one")
		return
	}
	if s.writeErr(w, "monitor", err) {
		return
	}
	s.audit.write(who(r), "api", "monitor-change", out.ID+" "+redactJSON(out.Line()))
	log.Printf("monitor: %s changed by %q (api)", out.ID, who(r))
	api.JSON(w, http.StatusOK, map[string]any{"version": version, "monitor": apiMonitorOf(out, true)})
}

var errType = errors.New("type changed")

// DELETE /api/v1/monitors/{id}: removes a web monitor (204).
func (s *server) apiMonitorDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var line string
	err := s.st.UpdateMonitors(func(ms []Monitor) ([]Monitor, error) {
		for i, m := range ms {
			if m.ID == id {
				line = m.Line()
				return append(ms[:i:i], ms[i+1:]...), nil
			}
		}
		return nil, errNoMonitor
	})
	if s.writeErr(w, "monitor", err) {
		return
	}
	s.audit.write(who(r), "api", "monitor-remove", id+" "+redactJSON(line))
	log.Printf("monitor: %s removed by %q (api)", id, who(r))
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/runs {"kind": "round"|"report"}: queues it now (202), as the page's button
// does; the worker runs it. One of each kind at a time: 409 already_queued.
func (s *server) apiRunNow(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Kind string `json:"kind"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if b.Kind != "round" && b.Kind != "report" {
		api.Fail(w, http.StatusUnprocessableEntity, api.Problem{Error: api.CodeInvalid, Message: "kind: round or report",
			Fields: []api.FieldError{{Field: "kind", Code: "one_of"}}})
		return
	}
	now := time.Now().UTC()
	err := s.st.Enqueue(b.Kind, jobs.ManualKey(b.Kind), who(r), now, now)
	if errors.Is(err, jobs.ErrQueued) {
		api.Error(w, http.StatusConflict, "already_queued", "a "+b.Kind+" asked for by hand is already waiting or running")
		return
	}
	if err != nil {
		s.apiFail(w, "run now", err)
		return
	}
	s.audit.write(who(r), "api", "run-"+b.Kind, "")
	log.Printf("%s: queued by %q (api)", b.Kind, who(r))
	api.JSON(w, http.StatusAccepted, map[string]any{"version": version, "queued": true, "kind": b.Kind, "at": api.Time(now)})
}

// GET /api/v1/config: the config file as the worker last saw it (the page reads no file). The
// lines' JSON addresses and the refusal's text (which may quote a line) follow fullRead.
func (s *server) apiConfig(w http.ResponseWriter, r *http.Request) {
	seen, ok, err := s.st.FilesSeen()
	if err != nil {
		s.apiFail(w, "config", err)
		return
	}
	out := map[string]any{"version": version, "reported": ok}
	if ok {
		full := s.fullRead(r)
		rules, watch := append([]string{}, seen.Rules...), []string{}
		for _, l := range seen.Watch {
			if !full {
				l = redactJSON(l)
			}
			watch = append(watch, l)
		}
		c := map[string]any{"path": seen.Path, "digest": seen.Digest, "loaded_at": timeOr(seen.LoadedAt),
			"from_last_good": seen.FromLastGood, "refused": seen.Error != "", "error_at": timeOr(seen.ErrorAt),
			"rules": rules, "watch": watch, "targets": seen.Targets, "skips": seen.Skips, "seen_at": api.Time(seen.SeenAt)}
		if full {
			c["error"] = seen.Error
		}
		out["config"] = c
		out["stale"] = time.Since(seen.SeenAt) > 5*time.Minute // the worker stopped reporting
	}
	api.JSON(w, http.StatusOK, out)
}
