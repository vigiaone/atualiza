package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/auth/authdb"
	"gitlab.gutocarvalho.net/open/base/goweb/feedback"
)

// Sign-in comes from open/gcn/goweb/auth: Mastodon roles (the default, as before),
// any OIDC provider, or local accounts (ATUALIZA_AUTH). Everyone it lets in may see the
// page (viewer and up).

const sessionCookie = "__Host-atualiza"

// authDBEnv names the panel's sign-in database; it holds a password, so a variable.
const authDBEnv = "ATUALIZA_AUTH_DB"

// signInDB puts the accounts, API tokens, ended sessions and failed sign-ins in target
// (ATUALIZA_AUTH_DB) when it is set, so several replicas of the panel answer as one (decision
// 0008); without it they stay in the panel's folder. What the files hold comes in the first
// time. The server and the user and token commands all go through here: a command left on the
// files would change an account nobody reads. Call close when done.
func signInDB(target string, ac *auth.Config, t *auth.Tokens) (close func(), err error) {
	if target == "" {
		return func() {}, nil
	}
	d, err := authdb.Setup(target, ac, t)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", authDBEnv, err)
	}
	return func() { d.SQL.Close() }, nil
}

// newAuth builds the sign-in. cfg.auth comes from the environment (loadWebConfig); when
// it is empty (tests, older setups) the Mastodon fields of webConfig are used.
func (s *server) newAuth() (*auth.Auth, error) {
	ac := s.cfg.auth
	if ac.Provider == nil {
		roles, err := auth.ParseRoles(strings.Join(s.cfg.roles, ","))
		if err != nil {
			return nil, err
		}
		ac = auth.Config{
			BaseURL:    s.cfg.baseURL,
			Secret:     s.cfg.secret,
			SessionTTL: s.cfg.sessionTTL,
			Roles:      roles,
			Provider:   &auth.Mastodon{Instance: s.cfg.instance, ClientID: s.cfg.clientID, ClientSecret: s.cfg.clientSecret},
		}
		ac.DB = s.cfg.auth.DB
		// sign-out is kept across restarts, as FromEnv does (goweb 0015)
		if s.cfg.auditDir != "" {
			ac.SessionsFile = filepath.Join(s.cfg.auditDir, "sessions.json")
		}
	}
	ac.App = "atualiza"
	ac.HTTPClient = s.client
	ac.Title, ac.Family, ac.Version = "atualiza", s.cfg.family, version
	ac.Lang = s.language
	ac.Feedback = func(lang string) feedback.View { return s.cfg.feedback.View("atualiza", version, lang) }
	ac.OnError = func(w http.ResponseWriter, r *http.Request, status int, key string) {
		if key == auth.ErrUpstream {
			key = "instance" // the page's text for it
		}
		s.renderError(w, r, status, key)
	}
	ac.OnEvent = func(_ *http.Request, e auth.Event) {
		s.audit.write(e.Account, strings.Join(e.Roles, ","), e.Kind, e.Detail)
	}
	return auth.New(ac)
}
