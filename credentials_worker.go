package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/creds"
)

// Credentials saved on the page, the worker's side. The page seals each value with the
// worker's public key (bound to its service: "credential|<service>"); only the worker,
// holding ATUALIZA_WORKER_KEY, opens them, at the start of each round. A credential saved
// on the page wins over the environment's.
//
// Services: github (any token without scopes), dockerhub ("user:token"), and one per
// host the operator's rules and watch files name: gitlab@<host>, forgejo@<host>. A host
// token is only sent to that exact host, and never for a monitor added on the page (it
// could otherwise read what only the token sees: private projects).

// credentialServices lists what the page offers: github and dockerhub, then a GitLab or
// Forgejo slot per host found in the rules and watch entries given.
func credentialServices(rules []Rule, watches []Watch) []string {
	hosts := map[string]bool{}
	add := func(kind, target string) {
		base, _, ok := strings.Cut(target, "|")
		if !ok {
			return
		}
		svc := map[string]string{"gitlab": "gitlab", "gitea": "forgejo"}[kind]
		p, err := url.Parse(base)
		if svc == "" || err != nil || p.Scheme != "https" || p.Host == "" {
			return
		}
		hosts[svc+"@"+strings.ToLower(p.Host)] = true
	}
	for _, r := range rules {
		k := r.Kind
		if k == "build" {
			k = r.Build
		}
		add(k, r.Target)
	}
	for _, w := range watches {
		add(w.Kind, w.Target)
	}
	out := []string{"github", "dockerhub"}
	var extra []string
	for h := range hosts {
		extra = append(extra, h)
	}
	sort.Strings(extra)
	return append(out, extra...)
}

// serviceKind is "github", "dockerhub", "gitlab" or "forgejo"; host is set for the last two.
func serviceKind(svc string) (kind, host string) {
	kind, host, _ = strings.Cut(svc, "@")
	return kind, host
}

// withCredentials opens the saved credentials and returns the config that uses them, and
// tells the page, per service, what is in use (web, env, none).
func (w *worker) withCredentials(services []string) *config {
	opened := map[string]string{}
	if w.key != nil {
		sealed, err := w.st.SealedCredentials()
		if err != nil {
			log.Printf("credentials: %v", err)
		}
		for svc, s := range sealed {
			v, err := w.key.OpenBound(s, creds.Binding(svc))
			if err != nil {
				log.Printf("credential %s: %v", svc, err)
				continue
			}
			opened[svc] = v
		}
	}
	c := *w.cfg
	c.hostTokens = map[string]string{}
	for _, svc := range services {
		use := "none"
		kind, _ := serviceKind(svc)
		switch {
		case opened[svc] != "":
			use = "web"
			switch kind {
			case "github":
				c.ghToken = opened[svc]
			case "dockerhub":
				c.hubLogin = opened[svc]
			default:
				c.hostTokens[svc] = opened[svc]
			}
		case kind == "github" && w.cfg.ghToken != "":
			use = "env"
		}
		if err := w.st.SetInUse(svc, use); err != nil {
			log.Printf("credentials: %v", err)
		}
	}
	return &c
}

// testCredential checks a saved credential with its service, never printing it.
func (w *worker) testCredential(ctx context.Context, svc string) (string, bool) {
	if w.key == nil {
		return "the worker has no key (ATUALIZA_WORKER_KEY)", false
	}
	sealed, err := w.st.SealedCredentials()
	if err != nil || sealed[svc] == "" {
		return fmt.Sprintf("no %s credential saved", svc), false
	}
	secret, err := w.key.OpenBound(sealed[svc], creds.Binding(svc))
	if err != nil {
		return fmt.Sprintf("%s: %v", svc, err), false
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	hc := w.credClient
	if hc == nil {
		hc = publicClient(20 * time.Second) // hosts may come from web monitors
	}
	ok, detail := checkCredential(ctx, hc, svc, secret)
	if err := w.st.SetCredentialCheck(svc, ok, detail, w.now().UTC()); err != nil {
		return err.Error(), false
	}
	return svc + ": " + detail, ok
}

// credentialAPIs: where each service is checked (tests point them at fakes).
var credentialAPIs = struct{ GitHub, Hub, Scheme string }{"https://api.github.com", "https://hub.docker.com", "https://"}

// checkCredential asks the service whether the credential works. GitHub tokens with
// scopes and GitLab tokens that can write are refused: atualiza only reads releases.
func checkCredential(ctx context.Context, hc *http.Client, svc, secret string) (bool, string) {
	kind, host := serviceKind(svc)
	get := func(rawURL, auth string) (*http.Response, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		r.Header.Set("User-Agent", "atualiza/"+version)
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Authorization", auth)
		return hc.Do(r)
	}
	var resp *http.Response
	var err error
	switch kind {
	case "github":
		resp, err = get(credentialAPIs.GitHub+"/rate_limit", "Bearer "+secret)
	case "dockerhub":
		user, token, ok := strings.Cut(secret, ":")
		if !ok {
			return false, "expected user and token"
		}
		if _, err := hubLogin(ctx, hc, credentialAPIs.Hub, "atualiza/"+version, user, token); err != nil {
			return false, err.Error()
		}
		return true, "valid · logged in as " + user
	case "gitlab":
		resp, err = get(credentialAPIs.Scheme+host+"/api/v4/personal_access_tokens/self", "Bearer "+secret)
	case "forgejo":
		resp, err = get(credentialAPIs.Scheme+host+"/api/v1/user", "token "+secret)
	default:
		return false, "unknown service"
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return false, "no answer (timeout)"
		}
		return false, "no answer"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return false, fmt.Sprintf("refused (HTTP %d)", resp.StatusCode)
	}
	switch kind {
	case "github":
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		scopes, classic := resp.Header["X-Oauth-Scopes"]
		switch {
		case !classic:
			return true, "valid · fine-grained token"
		case strings.TrimSpace(strings.Join(scopes, "")) == "":
			return true, "valid · no scopes (public read only)"
		default:
			return false, "valid but has scopes: " + strings.Join(scopes, ", ") + " · use a token without scopes"
		}
	case "gitlab":
		var d struct {
			Scopes []string `json:"scopes"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d)
		for _, s := range d.Scopes {
			if s == "api" || s == "sudo" || s == "admin_mode" || strings.HasPrefix(s, "write_") {
				return false, "valid but can write (" + strings.Join(d.Scopes, ", ") + ") · use read_api only"
			}
		}
		if !slices.Contains(d.Scopes, "read_api") {
			return true, "valid · scopes: " + strings.Join(d.Scopes, ", ")
		}
		return true, "valid · read_api"
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return true, "valid · token accepted"
}
