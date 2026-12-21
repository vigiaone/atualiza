package main

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

// Settings → Notifications: where the news, the report and failure notices go. The form
// of each kind is built from its declared fields (goweb notify.Kinds); secrets are sealed
// for the worker and never shown back. Administrators change channels; everyone signed in
// sees them and the latest deliveries.

type channelView struct {
	notify.Channel
	KindLabel string
	Fields    []fieldView
}

type fieldView struct {
	notify.Field
	Value  string
	Saved  bool // a secret is stored
	ErrKey string
}

type notificationsView struct {
	pageView
	Channels   []channelView
	Kinds      []notify.Kind
	Deliveries []notify.Delivery
	CanEdit    bool
	WorkerKey  bool
	NoNews     bool // channels exist but none receives the news
	Msg        string
	Refresh    int
}

type channelFormView struct {
	pageView
	Kind     notify.Kind
	ID       int64
	Name     string
	Enabled  bool
	Receives []string
	Fields   []fieldView
	Receive  []string // the choices
	Err      string
}

func (s *server) notificationRoutes(mux *http.ServeMux) {
	mux.Handle("GET /settings/notifications", s.auth.Require(auth.Viewer, http.HandlerFunc(s.handleNotifications)))
	mux.Handle("GET /settings/notifications/form", s.auth.Require(auth.Admin, http.HandlerFunc(s.handleChannelForm)))
	mux.Handle("POST /settings/notifications/save", s.auth.Require(auth.Admin, s.auth.CSRF(http.HandlerFunc(s.handleChannelSave))))
	mux.Handle("POST /settings/notifications/state", s.auth.Require(auth.Admin, s.auth.CSRF(http.HandlerFunc(s.handleChannelState))))
}

func (s *server) settingsView(w http.ResponseWriter, r *http.Request, sub string) pageView {
	u, _ := s.auth.User(r)
	v := s.view(w, r)
	v.Account, v.At, v.Local, v.Nav, v.Sub = u.Name, u.Provider == "mastodon", u.Provider == "local", "settings", sub
	v.Admin = u.Level >= auth.Admin
	v.CSRF = s.auth.CSRFInput(w, r)
	return v
}

func (s *server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	u, _ := s.auth.User(r)
	v := notificationsView{pageView: s.settingsView(w, r, "notifications"), Kinds: notify.Kinds, CanEdit: u.Level >= auth.Admin}
	chans, err := s.st.Channels()
	if err != nil {
		log.Printf("channels: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	news := 0
	for _, c := range chans {
		v.Channels = append(v.Channels, s.channelViewOf(c))
		if c.Enabled && c.Gets("news") {
			news++
		}
	}
	v.NoNews = len(chans) > 0 && news == 0
	if v.Deliveries, err = s.st.Deliveries(20); err != nil {
		log.Printf("deliveries: %v", err)
	}
	pub, _ := s.st.Meta("worker_pubkey")
	v.WorkerKey = pub != ""
	if pending, _ := s.st.Pending(); pending {
		v.Refresh = 5
	}
	if msg := r.URL.Query().Get("done"); v.T["done_"+msg] != "" {
		v.Msg = "done_" + msg
	}
	s.renderPage(w, http.StatusOK, "notifications.html", v)
}

func (s *server) channelViewOf(c notify.Channel) channelView {
	v := channelView{Channel: c, KindLabel: c.Kind}
	if k, ok := notify.KindByName(c.Kind); ok {
		v.KindLabel = k.Label
		for _, f := range k.Fields {
			fv := fieldView{Field: f, Value: c.Settings[f.Key]}
			if f.Type == notify.FSecret {
				fv.Value, fv.Saved = "", c.Sealed[f.Key] != ""
			}
			v.Fields = append(v.Fields, fv)
		}
	}
	return v
}

// handleChannelForm: ?kind= a new channel, ?id= one to change.
func (s *server) handleChannelForm(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := channelFormView{pageView: s.settingsView(w, r, "notifications"), Enabled: true, Receives: []string{"news", "report"}}
	if id, err := strconv.ParseInt(q.Get("id"), 10, 64); err == nil {
		c, err := s.st.Channel(id)
		k, ok := notify.KindByName(c.Kind)
		if err != nil || !ok {
			s.renderError(w, r, http.StatusNotFound, "internal")
			return
		}
		d.Kind, d.ID, d.Name, d.Enabled, d.Receives, d.Fields = k, c.ID, c.Name, c.Enabled, c.Receives, s.channelViewOf(c).Fields
	} else {
		k, ok := notify.KindByName(q.Get("kind"))
		if !ok {
			s.renderError(w, r, http.StatusNotFound, "internal")
			return
		}
		d.Kind, d.Name = k, k.Label
		for _, f := range k.Fields {
			d.Fields = append(d.Fields, fieldView{Field: f, Value: f.Default})
		}
	}
	s.renderChannelForm(w, http.StatusOK, d)
}

func (s *server) renderChannelForm(w http.ResponseWriter, status int, d channelFormView) {
	d.Receive = receives
	s.renderPage(w, status, "channel_form.html", d)
}

func (s *server) renderPage(w http.ResponseWriter, status int, name string, v any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, v); err != nil {
		log.Printf("template: %v", err)
	}
}

func printableName(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// handleChannelSave creates or changes a channel (administrators). Secret fields left
// empty keep what is stored; filled ones are sealed for the worker.
func (s *server) handleChannelSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	var old notify.Channel
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	kindName := r.PostFormValue("kind")
	if id > 0 {
		var err error
		if old, err = s.st.Channel(id); err != nil {
			s.renderError(w, r, http.StatusNotFound, "internal")
			return
		}
		kindName = old.Kind // the kind of a channel does not change
	}
	kind, ok := notify.KindByName(kindName)
	if !ok {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	values := notify.Values{}
	for _, f := range kind.Fields {
		values[f.Key] = r.PostFormValue("f_" + f.Key)
	}
	keep := map[string]bool{}
	for k, v := range old.Sealed {
		keep[k] = v != ""
	}
	clean, errs := kind.Check(values, keep)
	// a kept secret is bound to the destination it was saved for: if that changed, it must
	// be typed again (else the page could send a stored secret somewhere else)
	for _, f := range kind.Fields {
		if f.Type == notify.FSecret && keep[f.Key] && strings.TrimSpace(values[f.Key]) == "" &&
			kind.Binding(f.Key, clean) != kind.Binding(f.Key, old.Settings) {
			errs = append(errs, notify.FieldError{Key: f.Key, Msg: "e_reenter"})
		}
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	recv := r.PostForm["receives"]
	formErr := ""
	switch {
	case utf8.RuneCountInString(name) == 0 || utf8.RuneCountInString(name) > 60 || !printableName(name):
		formErr = "ch_e_name"
	case slices.ContainsFunc(recv, func(x string) bool { return !slices.Contains(receives, x) }):
		formErr = "ch_e_receives"
	}
	if len(errs) > 0 || formErr != "" {
		d := channelFormView{pageView: s.settingsView(w, r, "notifications"), Kind: kind, ID: id, Name: name,
			Enabled: r.PostFormValue("enabled") == "1", Receives: recv, Err: formErr}
		for _, f := range kind.Fields {
			fv := fieldView{Field: f, Value: values[f.Key], Saved: keep[f.Key]}
			if f.Type == notify.FSecret {
				fv.Value = "" // never echo a secret back
			}
			for _, e := range errs {
				if e.Key == f.Key {
					fv.ErrKey = e.Msg
				}
			}
			d.Fields = append(d.Fields, fv)
		}
		if formErr == "" {
			d.Err = "ch_e_fields"
		}
		s.renderChannelForm(w, http.StatusUnprocessableEntity, d)
		return
	}
	c := notify.Channel{ID: id, Kind: kind.Name, Name: name, Enabled: r.PostFormValue("enabled") == "1",
		Settings: map[string]string{}, Sealed: map[string]string{}, Receives: recv}
	pub := ""
	for _, f := range kind.Fields {
		v, ok := clean[f.Key]
		if !ok {
			continue
		}
		if f.Type != notify.FSecret {
			c.Settings[f.Key] = v
			continue
		}
		if pub == "" {
			if pub, _ = s.st.Meta("worker_pubkey"); pub == "" {
				d := channelFormView{pageView: s.settingsView(w, r, "notifications"), Kind: kind, ID: id, Name: name, Enabled: c.Enabled,
					Receives: recv, Fields: s.channelViewOf(notify.Channel{Kind: kind.Name, Settings: c.Settings, Sealed: old.Sealed}).Fields, Err: "cred_e_no_key"}
				s.renderChannelForm(w, http.StatusConflict, d)
				return
			}
		}
		sealed, err := seal.SealBound(pub, v, kind.Binding(f.Key, clean))
		if err != nil {
			log.Printf("seal: %v", err)
			s.renderError(w, r, http.StatusInternalServerError, "internal")
			return
		}
		c.Sealed[f.Key] = sealed
	}
	u, _ := s.auth.User(r)
	now := time.Now().UTC()
	var err error
	msg := "ch_saved"
	if id > 0 {
		err = s.st.UpdateChannel(c, u.Name, now)
	} else {
		_, err = s.st.CreateChannel(c, u.Name, now)
		msg = "ch_created"
	}
	if err != nil {
		log.Printf("channel save: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	s.audit.write(u.ID, u.Level.String(), "channel-"+msg, kind.Name+" "+name)
	http.Redirect(w, r, "/settings/notifications?done="+msg, http.StatusSeeOther)
}

// stateDone: where each operation lands (constant URLs, never built from the request).
var stateDone = map[string]string{
	"enable":  "/settings/notifications?done=ch_enable",
	"disable": "/settings/notifications?done=ch_disable",
	"delete":  "/settings/notifications?done=ch_delete",
	"test":    "/settings/notifications?done=ch_test",
	"import":  "/settings/notifications?done=ch_importing",
}

// handleChannelState: on, off, delete (only when off) or test a channel; or import the
// environment's Mastodon account (the worker does it: it has the token).
func (s *server) handleChannelState(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	u, _ := s.auth.User(r)
	now := time.Now().UTC()
	op := r.PostFormValue("op")
	if _, ok := stateDone[op]; !ok {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	if op == "import" {
		if err := s.st.Enqueue("import_channels", "import@channels", u.Name, now, now); err != nil && !errors.Is(err, jobs.ErrQueued) {
			log.Printf("queue: %v", err)
			s.renderError(w, r, http.StatusInternalServerError, "internal")
			return
		}
		http.Redirect(w, r, stateDone[op], http.StatusSeeOther)
		return
	}
	id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	c, err := s.st.Channel(id)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "internal")
		return
	}
	switch op {
	case "enable", "disable":
		err = s.st.SetChannelEnabled(id, op == "enable", u.Name, now)
	case "delete":
		if c.Enabled {
			s.renderError(w, r, http.StatusConflict, "form")
			return
		}
		err = s.st.DeleteChannel(id)
	case "test":
		err = s.st.EnqueueWith("test_channel", "test@ch"+strconv.FormatInt(id, 10), strconv.FormatInt(id, 10), u.Name, now, now)
		if errors.Is(err, jobs.ErrQueued) {
			err = nil
		}
	}
	if err != nil {
		log.Printf("channel %s: %v", op, err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	s.audit.write(u.ID, u.Level.String(), "channel-"+op, c.Name)
	http.Redirect(w, r, stateDone[op], http.StatusSeeOther)
}
