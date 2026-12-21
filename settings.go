package main

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
)

// Settings → Schedule: administrators change when the worker runs the rounds and the
// report and can hold the alerts; editors can ask for a round or the report now; everyone
// signed in sees it, the worker's state and the latest jobs.

// workerAlive: the worker ticks every 30 s; two minutes of silence means it is down.
const workerAlive = 2 * time.Minute

// tzChoices are offered in the time zone list (plus the current one).
var tzChoices = []string{"America/Sao_Paulo", "America/Campo_Grande", "America/Cuiaba", "America/Manaus", "America/Fortaleza", "UTC", "Europe/Lisbon"}

type settingsView struct {
	pageView
	S          jobs.Schedule
	Saved      bool
	Changed    jobs.ScheduleMeta
	Next       []time.Time
	ReportAt   time.Time
	Muted      bool
	Alive      bool
	LastSeen   time.Time
	Jobs       []jobs.Job
	Log        []jobs.LogEntry
	Pending    bool
	CanEdit    bool // administrators
	CanRun     bool // editors and up
	Every      []int
	Minutes    []int
	Hours      []int
	TZs        []string
	Tomorrow08 time.Time
	Msg, Err   string
	Refresh    int
}

func (s *server) settingsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /settings", s.auth.Require(auth.Viewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderSettings(w, r, http.StatusOK, r.URL.Query().Get("done"), "")
	})))
	mux.Handle("POST /settings/save", s.auth.Require(auth.Admin, s.auth.CSRF(http.HandlerFunc(s.handleSettingsSave))))
	mux.Handle("POST /settings/run", s.auth.Require(auth.Editor, s.auth.CSRF(http.HandlerFunc(s.handleSettingsRun))))
}

// schedule is the saved schedule, or the one the worker will write on its first tick.
func (s *server) schedule() (jobs.Schedule, bool) {
	if sc, ok, err := s.st.Schedule(); err == nil && ok {
		return sc, true
	}
	return jobs.Schedule{EveryHours: 1, Minute: 47, Daily: true, DailyHour: 9, TZ: s.cfg.loc.String()}, false
}

func (s *server) renderSettings(w http.ResponseWriter, r *http.Request, status int, msg, errKey string) {
	u, _ := s.auth.User(r)
	v := settingsView{pageView: s.view(w, r)}
	v.Account, v.At, v.Local, v.Nav = u.Name, u.Provider == "mastodon", u.Provider == "local", "settings"
	v.Admin = u.Level >= auth.Admin
	v.CSRF = s.auth.CSRFInput(w, r)
	sc, saved := s.schedule()
	now := time.Now()
	v.S, v.Saved, v.Next, v.Muted, v.Every = sc, saved, sc.NextSlots(now, 4), sc.Muted(now), jobs.EveryChoices
	if sc.Daily {
		v.ReportAt = sc.DailyAt(now)
		if !v.ReportAt.After(now) {
			v.ReportAt = v.ReportAt.AddDate(0, 0, 1)
		}
	}
	v.CanEdit, v.CanRun = u.Level >= auth.Admin, u.Level >= auth.Editor
	var err error
	fail := func(what string, err error) {
		log.Printf("settings %s: %v", what, err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
	}
	if v.Changed, err = s.st.ScheduleChanged(); err != nil {
		fail("schedule", err)
		return
	}
	if v.LastSeen, err = s.st.WorkerLastSeen(); err != nil {
		fail("worker", err)
		return
	}
	v.Alive = !v.LastSeen.IsZero() && now.Sub(v.LastSeen) < workerAlive
	if v.Jobs, err = s.st.Jobs(15); err != nil {
		fail("jobs", err)
		return
	}
	if v.Log, err = s.st.ScheduleLog(10); err != nil {
		fail("log", err)
		return
	}
	if v.Pending, err = s.st.Pending(); err != nil {
		fail("jobs", err)
		return
	}
	if v.Pending {
		v.Refresh = 5 // reload while a job waits or runs (no script)
	}
	for i := range 60 {
		v.Minutes = append(v.Minutes, i)
	}
	for i := range 24 {
		v.Hours = append(v.Hours, i)
	}
	v.TZs = tzChoices
	if !slices.Contains(v.TZs, sc.TZ) {
		v.TZs = append([]string{sc.TZ}, v.TZs...)
	}
	l := now.In(sc.Loc())
	v.Tomorrow08 = time.Date(l.Year(), l.Month(), l.Day()+1, 8, 0, 0, 0, sc.Loc())
	if _, ok := v.T["done_"+msg]; ok {
		v.Msg = "done_" + msg
	}
	v.Err = errKey
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, "settings.html", v); err != nil {
		log.Printf("template: %v", err)
	}
}

// handleSettingsSave changes the schedule (administrators).
func (s *server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	old, _ := s.schedule()
	atoi := func(k string) int {
		n, err := strconv.Atoi(r.PostFormValue(k))
		if err != nil {
			return -1
		}
		return n
	}
	sc := jobs.Schedule{EveryHours: atoi("every"), Minute: atoi("minute"), Daily: r.PostFormValue("report") == "1",
		DailyHour: atoi("report_hour"), TZ: r.PostFormValue("tz"), MuteUntil: old.MuteUntil}
	if sc.Validate() != nil || (!slices.Contains(tzChoices, sc.TZ) && sc.TZ != old.TZ) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, "", "set_e_schedule")
		return
	}
	now := time.Now()
	switch r.PostFormValue("mute") {
	case "keep":
	case "none":
		sc.MuteUntil = time.Time{}
	case "2h":
		sc.MuteUntil = now.Add(2 * time.Hour).UTC()
	case "tomorrow":
		l := now.In(sc.Loc())
		sc.MuteUntil = time.Date(l.Year(), l.Month(), l.Day()+1, 8, 0, 0, 0, sc.Loc()).UTC()
	default:
		s.renderSettings(w, r, http.StatusUnprocessableEntity, "", "set_e_schedule")
		return
	}
	if sc.MuteUntil.Sub(now) > jobs.MaxMute {
		sc.MuteUntil = now.Add(jobs.MaxMute).UTC()
	}
	u, _ := s.auth.User(r)
	if err := s.st.SaveSchedule(sc, u.Name, sc.Describe("report"), now.UTC()); err != nil {
		log.Printf("schedule save: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	s.audit.write(u.ID, u.Level.String(), "schedule", sc.Describe("report"))
	http.Redirect(w, r, "/settings?done=saved", http.StatusSeeOther)
}

// handleSettingsRun queues a round or the report now (editors), one of each at a time.
func (s *server) handleSettingsRun(w http.ResponseWriter, r *http.Request) {
	kind := r.PostFormValue("kind")
	if kind != "round" && kind != "report" {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	u, _ := s.auth.User(r)
	now := time.Now().UTC()
	err := s.st.Enqueue(kind, jobs.ManualKey(kind), u.Name, now, now)
	switch {
	case errors.Is(err, jobs.ErrQueued):
		http.Redirect(w, r, "/settings?done=already", http.StatusSeeOther)
	case err != nil:
		log.Printf("queue: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
	default:
		s.audit.write(u.ID, u.Level.String(), "run-"+kind, "")
		http.Redirect(w, r, "/settings?done=queued", http.StatusSeeOther)
	}
}
