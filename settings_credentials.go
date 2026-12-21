package main

import (
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/creds"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

// Settings → Credentials: tokens that lift the upstreams' limits or reach private
// repositories. The page seals what is typed with the worker's public key and stores only
// that; it cannot read a credential back, and never shows one. Administrators save, test
// and delete; everyone signed in sees the state.

type credentialRow struct {
	creds.Credential
	Kind, Host string // github, dockerhub, gitlab, forgejo; the host for the last two
}

type credentialsView struct {
	pageView
	Creds     []credentialRow
	CanEdit   bool
	WorkerKey bool // the worker published its key (else nothing can be saved)
	Msg, Err  string
	Refresh   int
}

func (s *server) credentialRoutes(mux *http.ServeMux) {
	mux.Handle("GET /settings/credentials", s.auth.Require(auth.Viewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderCredentials(w, r, http.StatusOK, r.URL.Query().Get("done"), "")
	})))
	mux.Handle("POST /settings/credentials", s.auth.Require(auth.Admin, s.auth.CSRF(http.HandlerFunc(s.handleCredentialPost))))
}

func (s *server) services() []string {
	f := s.fileLists()
	return credentialServices(f.Rules, f.Watches)
}

func (s *server) renderCredentials(w http.ResponseWriter, r *http.Request, status int, msg, errKey string) {
	u, _ := s.auth.User(r)
	v := credentialsView{pageView: s.view(w, r), CanEdit: u.Level >= auth.Admin, Err: errKey}
	v.Account, v.At, v.Local, v.Nav, v.Sub = u.Name, u.Provider == "mastodon", u.Provider == "local", "settings", "credentials"
	v.Admin = u.Level >= auth.Admin
	v.CSRF = s.auth.CSRFInput(w, r)
	list, err := s.st.Credentials(s.services())
	if err != nil {
		log.Printf("credentials: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	for _, c := range list {
		k, h := serviceKind(c.Service)
		v.Creds = append(v.Creds, credentialRow{Credential: c, Kind: k, Host: h})
	}
	pub, _ := s.st.Meta("worker_pubkey")
	v.WorkerKey = pub != ""
	if pending, _ := s.st.Pending(); pending {
		v.Refresh = 5
	}
	if _, ok := v.T["done_"+msg]; ok {
		v.Msg = "done_" + msg
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, "credentials.html", v); err != nil {
		log.Printf("template: %v", err)
	}
}

// tokenOK: a token is 8-256 visible ASCII characters, no spaces.
func tokenOK(v string) bool {
	if len(v) < 8 || len(v) > 256 {
		return false
	}
	for _, r := range v {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

var hubUserRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,38}$`)

func (s *server) handleCredentialPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	svc, op := r.PostFormValue("service"), r.PostFormValue("op")
	if !slices.Contains(s.services(), svc) {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	u, _ := s.auth.User(r)
	now := time.Now().UTC()
	switch op {
	case "save":
		value := r.PostFormValue("value")
		if kind, _ := serviceKind(svc); kind == "dockerhub" {
			user := r.PostFormValue("user")
			if !hubUserRE.MatchString(user) || !tokenOK(value) {
				s.renderCredentials(w, r, http.StatusUnprocessableEntity, "", "cred_e_invalid")
				return
			}
			value = user + ":" + value
		} else if !tokenOK(value) {
			s.renderCredentials(w, r, http.StatusUnprocessableEntity, "", "cred_e_invalid")
			return
		}
		pub, err := s.st.Meta("worker_pubkey")
		if err != nil || pub == "" {
			s.renderCredentials(w, r, http.StatusConflict, "", "cred_e_no_key")
			return
		}
		sealed, err := seal.SealBound(pub, value, creds.Binding(svc))
		if err != nil {
			log.Printf("seal: %v", err)
			s.renderError(w, r, http.StatusInternalServerError, "internal")
			return
		}
		if err := s.st.SaveCredential(svc, sealed, u.Name, now); err != nil {
			log.Printf("credential save: %v", err)
			s.renderError(w, r, http.StatusInternalServerError, "internal")
			return
		}
		s.audit.write(u.ID, u.Level.String(), "credential-save", svc)
		s.queueCredentialTest(svc, u.Name, now)
		http.Redirect(w, r, "/settings/credentials?done=cred_saved", http.StatusSeeOther)
	case "test":
		s.queueCredentialTest(svc, u.Name, now)
		http.Redirect(w, r, "/settings/credentials?done=cred_testing", http.StatusSeeOther)
	case "delete":
		if err := s.st.DeleteCredential(svc); err != nil {
			log.Printf("credential delete: %v", err)
			s.renderError(w, r, http.StatusInternalServerError, "internal")
			return
		}
		s.audit.write(u.ID, u.Level.String(), "credential-delete", svc)
		http.Redirect(w, r, "/settings/credentials?done=cred_deleted", http.StatusSeeOther)
	default:
		s.renderError(w, r, http.StatusBadRequest, "form")
	}
}

func (s *server) queueCredentialTest(svc, by string, now time.Time) {
	if err := s.st.EnqueueWith("test_credential", "test@"+svc, svc, by, now, now); err != nil && !errors.Is(err, jobs.ErrQueued) {
		log.Printf("queue credential test: %v", err)
	}
}
