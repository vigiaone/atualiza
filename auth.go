package main

import (
	"net/http"
	"path/filepath"
	"strings"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

// Sign-in comes from open/gcn/goweb/auth: Mastodon roles (the default, as before),
// any OIDC provider, or local accounts (ATUALIZA_AUTH). Everyone it lets in may see the
// page (viewer and up).

const sessionCookie = "__Host-atualiza"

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
		// sign-out is kept across restarts, as FromEnv does (goweb 0015)
		if s.cfg.auditDir != "" {
			ac.SessionsFile = filepath.Join(s.cfg.auditDir, "sessions.json")
		}
	}
	ac.App = "atualiza"
	ac.HTTPClient = s.client
	ac.Title, ac.Family, ac.Version = "atualiza", s.cfg.family, version
	ac.Lang = s.language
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
