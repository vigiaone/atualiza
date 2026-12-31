package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/confkit"
	"gitlab.gutocarvalho.net/open/base/goweb/feedback"
	"gitlab.gutocarvalho.net/open/base/goweb/metrics"
	selfrelease "gitlab.gutocarvalho.net/open/base/goweb/release"
)

// The settings in atualiza.yaml (decision 0007): since 1.0 every setting that is not a secret
// comes from the file named by ATUALIZA_CONFIG, the worker's and the panel's alike. Each key
// stands for one ATUALIZA_* variable of 0.x and goes through the checks that variable did
// (loadConfigFrom, loadWebConfigFrom with goweb's auth.FromEnv): the loaders read the file
// through view, a getenv in which the file's keys are the only source of those variables.
// Unknown keys are refused, so a secret pasted in the file is refused too; errors name the key,
// never the value.
//
// The environment keeps where the process runs and its data (ATUALIZA_LISTEN, ATUALIZA_DATA,
// ATUALIZA_AUDIT_DIR, ATUALIZA_DB, ATUALIZA_AUTH_DB, ATUALIZA_CONFIG), the fixed secrets (ATUALIZA_SECRET,
// ATUALIZA_AUTH_KEY, ATUALIZA_WORKER_KEY) and the variables a configuration names: a *_env key
// (worker.mastodon.token_env: ...), worker.vigia_central.token_env, the client_id_env and
// client_secret_env of goweb's providers file. A variable 0.x read for a key of the file, set
// in the environment, stops the start (refuseFormerEnv): the file would silently win over it.
//
// The worker and the panel read the same file. The top-level keys are for both; worker.* only
// the worker reads, panel.* only the panel. Each process accepts a file only when the worker's
// checks pass (one file, one acceptance), the panel also its own. A file is read again every
// 30 s: the worker takes the lists at once (decision 0003), the panel lang; everything else is
// built at start and waits for a restart, which the log names. A file that does not load is
// refused, logged with the reason, and the last good one stays: the worker's copy in confkit's
// table, the panel's in the meta table (panel_config_last_good), as their acceptance differs.

type workerYAML struct {
	Sources        []string     `yaml:"sources"`
	Infra          *bool        `yaml:"infra"`
	InfraAPI       *bool        `yaml:"infra_api"`
	Report         *string      `yaml:"report"`
	ReportURL      *string      `yaml:"report_url"`
	MaxChars       *int         `yaml:"max_chars"`
	UpstreamTTL    *string      `yaml:"upstream_ttl"`
	MonitorsFile   *string      `yaml:"monitors_file"`
	PushURLEnv     *string      `yaml:"push_url_env"`
	GitHubTokenEnv *string      `yaml:"github_token_env"`
	K8s            *workerK8s   `yaml:"k8s"`
	SSH            *workerSSH   `yaml:"ssh"`
	Mastodon       *workerMasto `yaml:"mastodon"`
	VigiaCentral   *centralYAML `yaml:"vigia_central"` // remove this line with report.go
}

type workerK8s struct {
	GitLab   *string `yaml:"gitlab"`
	Project  *string `yaml:"project"`
	Ref      *string `yaml:"ref"`
	Path     *string `yaml:"path"`
	TokenEnv *string `yaml:"token_env"`
}

type workerSSH struct {
	KeyFile        *string `yaml:"key_file"`
	KnownHostsFile *string `yaml:"known_hosts_file"`
}

type workerMasto struct {
	URL      *string  `yaml:"url"`
	TokenEnv *string  `yaml:"token_env"`
	NotifyTo []string `yaml:"notify_to"`
}

// centralYAML is worker.vigia_central, read by report.go.
type centralYAML struct {
	URL          *string `yaml:"url"`
	TokenEnv     *string `yaml:"token_env"`
	InstanceName *string `yaml:"instance_name"`
}

type panelYAML struct {
	BaseURL        *string     `yaml:"base_url"`
	Family         *string     `yaml:"family"`
	Site           *string     `yaml:"site"`
	SiteURL        *string     `yaml:"site_url"`
	MonitorsFile   *string     `yaml:"monitors_file"`
	TrustedProxies []string    `yaml:"trusted_proxies"`
	SignIn         *signInYAML `yaml:"sign_in"`
	// Metrics is the /metrics listener (goweb metrics, its decision 0018). The panel's alone: the
	// worker runs on the host's network, where ":9090" would be every interface.
	Metrics metrics.Config `yaml:"metrics"`
	// Feedback: the links to report a problem or ask for a feature (goweb feedback, its decision 0029)
	Feedback feedback.Config `yaml:"feedback"`
	// Updates: the daily lookup of new versions of atualiza itself (goweb release, its decision 0022).
	Updates selfrelease.Config `yaml:"updates"`
}

// signInYAML is goweb's sign-in, one key per variable auth.FromEnv reads (as in centraliza and
// rastreia). goweb's providers file stays a file of its own: providers_file is its path.
type signInYAML struct {
	Type            *string  `yaml:"type"`
	ProvidersFile   *string  `yaml:"providers_file"`
	SessionTTL      *string  `yaml:"session_ttl"`
	SessionsFile    *string  `yaml:"sessions_file"`
	GlobalAdmins    []string `yaml:"global_admins"`
	Roles           []string `yaml:"roles"`
	ClientID        *string  `yaml:"client_id"`
	ClientSecretEnv *string  `yaml:"client_secret_env"`
	OIDC            *struct {
		Issuer        *string  `yaml:"issuer"`
		Scopes        []string `yaml:"scopes"`
		RolesClaim    *string  `yaml:"roles_claim"`
		OrgRolesClaim *string  `yaml:"org_roles_claim"`
		RolesOrg      *string  `yaml:"roles_org"`
		EndSession    *bool    `yaml:"end_session"`
		Prompt        *string  `yaml:"prompt"`
	} `yaml:"oidc"`
	Mastodon *struct {
		Instance *string `yaml:"instance"`
	} `yaml:"mastodon"`
	Local *struct {
		UsersFile *string `yaml:"users_file"`
		TOTPLevel *string `yaml:"totp_level"`
	} `yaml:"local"`
}

// fileKey is one key of atualiza.yaml and the variable it stands for. A secret key (*_env)
// holds the name of the variable that holds the value; the others hold the value.
type fileKey struct {
	key, env string
	secret   bool
	live     bool // changes without a restart
}

// scope is who reads a key: "worker", "panel", or "" (top level: both).
func (k fileKey) scope() string {
	s, _, ok := strings.Cut(k.key, ".")
	if ok && (s == "worker" || s == "panel") {
		return s
	}
	return ""
}

func (k fileKey) in(scope string) bool { s := k.scope(); return s == "" || s == scope }

// fileKeys: every key, in the file's order (config.example.yaml sets them all,
// TestExampleSetsEveryKey). report.go appends worker.vigia_central.*.
var fileKeys = []fileKey{
	{key: "lang", env: "ATUALIZA_LANG", live: true},
	{key: "timezone", env: "ATUALIZA_TIMEZONE"},
	{key: "worker.sources", env: "ATUALIZA_SOURCES"},
	{key: "worker.infra", env: "ATUALIZA_INFRA"},
	{key: "worker.infra_api", env: "ATUALIZA_INFRA_API"},
	{key: "worker.report", env: "ATUALIZA_REPORT"},
	{key: "worker.report_url", env: "ATUALIZA_REPORT_URL"},
	{key: "worker.max_chars", env: "ATUALIZA_MAX_CHARS"},
	{key: "worker.upstream_ttl", env: "ATUALIZA_UPSTREAM_TTL"},
	{key: "worker.monitors_file", env: "ATUALIZA_MONITORS"},
	{key: "worker.push_url_env", env: "ATUALIZA_PUSH_URL", secret: true},
	{key: "worker.github_token_env", env: "ATUALIZA_GITHUB_TOKEN", secret: true},
	{key: "worker.k8s.gitlab", env: "ATUALIZA_K8S_GITLAB"},
	{key: "worker.k8s.project", env: "ATUALIZA_K8S_PROJECT"},
	{key: "worker.k8s.ref", env: "ATUALIZA_K8S_REF"},
	{key: "worker.k8s.path", env: "ATUALIZA_K8S_PATH"},
	{key: "worker.k8s.token_env", env: "ATUALIZA_K8S_TOKEN", secret: true},
	{key: "worker.ssh.key_file", env: "ATUALIZA_SSH_KEY"},
	{key: "worker.ssh.known_hosts_file", env: "ATUALIZA_SSH_KNOWN_HOSTS"},
	{key: "worker.mastodon.url", env: "ATUALIZA_MASTODON_URL"},
	{key: "worker.mastodon.token_env", env: "ATUALIZA_MASTODON_TOKEN", secret: true},
	{key: "worker.mastodon.notify_to", env: "ATUALIZA_NOTIFY_TO"},
	{key: "panel.base_url", env: "ATUALIZA_BASE_URL"},
	{key: "panel.family", env: "ATUALIZA_FAMILY"},
	{key: "panel.site", env: "ATUALIZA_SITE"},
	{key: "panel.site_url", env: "ATUALIZA_SITE_URL"},
	{key: "panel.monitors_file", env: "ATUALIZA_MONITORS"},
	{key: "panel.trusted_proxies", env: "ATUALIZA_TRUSTED_PROXIES"},
	{key: "panel.sign_in.type", env: "ATUALIZA_AUTH"},
	{key: "panel.sign_in.providers_file", env: "ATUALIZA_AUTH_CONFIG"},
	{key: "panel.sign_in.session_ttl", env: "ATUALIZA_SESSION_TTL"},
	{key: "panel.sign_in.sessions_file", env: "ATUALIZA_SESSIONS_FILE"},
	{key: "panel.sign_in.global_admins", env: "ATUALIZA_GLOBAL_ADMINS"},
	{key: "panel.sign_in.roles", env: "ATUALIZA_ROLES"},
	{key: "panel.sign_in.client_id", env: "ATUALIZA_CLIENT_ID"},
	{key: "panel.sign_in.client_secret_env", env: "ATUALIZA_CLIENT_SECRET", secret: true},
	{key: "panel.sign_in.oidc.issuer", env: "ATUALIZA_OIDC_ISSUER"},
	{key: "panel.sign_in.oidc.scopes", env: "ATUALIZA_OIDC_SCOPES"},
	{key: "panel.sign_in.oidc.roles_claim", env: "ATUALIZA_OIDC_ROLES_CLAIM"},
	{key: "panel.sign_in.oidc.org_roles_claim", env: "ATUALIZA_OIDC_ORG_ROLES_CLAIM"},
	{key: "panel.sign_in.oidc.roles_org", env: "ATUALIZA_OIDC_ROLES_ORG"},
	{key: "panel.sign_in.oidc.end_session", env: "ATUALIZA_OIDC_END_SESSION"},
	{key: "panel.sign_in.oidc.prompt", env: "ATUALIZA_OIDC_PROMPT"},
	{key: "panel.sign_in.mastodon.instance", env: "ATUALIZA_INSTANCE"},
	{key: "panel.sign_in.local.users_file", env: "ATUALIZA_USERS_FILE"},
	{key: "panel.sign_in.local.totp_level", env: "ATUALIZA_TOTP_LEVEL"},
	{key: "panel.metrics.listen", env: "ATUALIZA_METRICS_LISTEN"},
	{key: "panel.feedback.show", env: "ATUALIZA_FEEDBACK_SHOW"},
	{key: "panel.feedback.url", env: "ATUALIZA_FEEDBACK_URL"},
	{key: "panel.feedback.help", env: "ATUALIZA_FEEDBACK_HELP"},
	{key: "panel.updates.check", env: "ATUALIZA_UPDATES_CHECK"},
}

// envOnly are the variables that stay in the environment (TestEveryVariableIsAKeyOrEnvOnly).
var envOnly = []string{
	"ATUALIZA_LISTEN", "ATUALIZA_DATA", "ATUALIZA_AUDIT_DIR", "ATUALIZA_DB", "ATUALIZA_AUTH_DB", "ATUALIZA_CONFIG",
	"ATUALIZA_SECRET", "ATUALIZA_AUTH_KEY", "ATUALIZA_WORKER_KEY",
}

// formerLists are the three text files of 0.11 and before: atualiza.yaml holds their lists.
var formerLists = []string{"ATUALIZA_RULES", "ATUALIZA_WATCH", "ATUALIZA_SSH_TARGETS"}

// keyFor is the key a variable stands for in scope ("" when none).
func keyFor(env, scope string) (fileKey, bool) {
	for _, k := range fileKeys {
		if k.env == env && (scope == "*" || k.in(scope)) {
			return k, true
		}
	}
	return fileKey{}, false
}

// former says whether a variable was a setting in 0.x: a key of the file, or a text file.
func former(env string) bool {
	if slices.Contains(formerLists, env) {
		return true
	}
	k, ok := keyFor(env, "*")
	return ok && !k.secret
}

// refuseFormerEnv stops a start with a setting still in the environment: since 1.0 it comes from
// atualiza.yaml only, and the file would silently win. It names the variable and the key,
// never the value.
func refuseFormerEnv(getenv func(string) string) error {
	var found []string
	seen := map[string]bool{}
	for _, k := range fileKeys {
		if k.secret || seen[k.env] || strings.TrimSpace(getenv(k.env)) == "" {
			continue
		}
		seen[k.env] = true
		var keys []string
		for _, o := range fileKeys {
			if o.env == k.env {
				keys = append(keys, o.key)
			}
		}
		found = append(found, k.env+" (set "+strings.Join(keys, " or ")+")")
	}
	for _, v := range formerLists {
		if strings.TrimSpace(getenv(v)) != "" {
			found = append(found, v+" (its list goes in atualiza.yaml: atualiza config import)")
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("since 1.0 the settings come from atualiza.yaml only; remove from the environment: %s", strings.Join(found, ", "))
}

// configPath is ATUALIZA_CONFIG, required since 1.0, with no former setting left in the
// environment.
func configPath() (string, error) {
	if err := refuseFormerEnv(os.Getenv); err != nil {
		return "", err
	}
	path := strings.TrimSpace(os.Getenv("ATUALIZA_CONFIG"))
	if path == "" {
		return "", errors.New("ATUALIZA_CONFIG is required: since 1.0 every setting comes from atualiza.yaml (see config.example.yaml)")
	}
	return path, nil
}

// fileSettings is what the file sets, by key: values, and for secrets the name of the variable
// that holds them. No secret value is ever held here.
type fileSettings struct {
	set map[string]string // "lang" → "pt"; "worker.mastodon.token_env" → "MASTO_TOKEN"
}

// keys are the keys it sets in scope, in the file's order.
func (f fileSettings) keys(scope string) []string {
	var out []string
	for _, k := range fileKeys {
		if _, ok := f.set[k.key]; ok && k.in(scope) {
			out = append(out, k.key)
		}
	}
	return out
}

// view is the getenv the loaders read, for scope: a variable a key of scope stands for comes
// from the file (a secret from the variable it names, else its own); a variable of 0.x's
// settings the file does not set is empty; everything else (where the process runs, the fixed
// secrets, names the configuration chose) comes from the environment.
func (f fileSettings) view(scope string, getenv func(string) string) func(string) string {
	return func(name string) string {
		k, ok := keyFor(name, scope)
		if !ok {
			if former(name) {
				return ""
			}
			return getenv(name)
		}
		v, set := f.set[k.key]
		switch {
		case k.secret && set:
			return getenv(v)
		case k.secret:
			return getenv(name)
		default:
			return v
		}
	}
}

// fileParser collects a file's settings and its first error.
type fileParser struct {
	f    fileSettings
	errs []error
}

func (p *fileParser) fail(key, why string) { p.errs = append(p.errs, fmt.Errorf("%s: %s", key, why)) }

func (p *fileParser) str(key string, v *string) {
	if v == nil {
		return
	}
	if strings.TrimSpace(*v) == "" {
		p.fail(key, "empty (leave the key out instead)")
		return
	}
	p.f.set[key] = strings.TrimSpace(*v)
}

func (p *fileParser) num(key string, v *int) {
	if v != nil {
		p.f.set[key] = strconv.Itoa(*v)
	}
}

// boolean: what the variable held for true and false (yes/no, on/off), so false wins too.
func (p *fileParser) boolean(key string, v *bool, yes, no string) {
	if v != nil {
		p.f.set[key] = map[bool]string{true: yes, false: no}[*v]
	}
}

// lst: one entry each, none empty or holding the variable's separator (sep). mayBeEmpty: []
// turns the setting off.
func (p *fileParser) lst(key, sep string, v []string, mayBeEmpty bool) {
	if v == nil {
		return
	}
	if len(v) == 0 && !mayBeEmpty {
		p.fail(key, "empty (leave the key out for the default)")
		return
	}
	for _, e := range v {
		if strings.TrimSpace(e) == "" || strings.Contains(e, ",") || sep == " " && strings.ContainsAny(e, " \t\r\n") {
			p.fail(key, "one entry per item, none empty, without the separator ("+map[string]string{",": "comma", " ": "space"}[sep]+")")
			return
		}
	}
	p.f.set[key] = strings.Join(v, sep)
}

// secret: a *_env key names its own variable or one outside ATUALIZA_*; never another
// ATUALIZA_* (the DSN, ATUALIZA_SECRET, the worker's key or another key's secret would go where
// this one's goes), a VIGIA_CENTRAL_* one (the central platform's token), or a variable another
// key names.
func (p *fileParser) secret(key string, v *string) {
	if v == nil {
		return
	}
	k, _ := keyByName(key)
	if err := confkit.CheckEnvName(key, *v); err != nil {
		p.errs = append(p.errs, err)
		return
	}
	if *v == "" {
		p.fail(key, "empty (leave the key out to read "+k.env+")")
		return
	}
	switch {
	case *v == k.env:
	case strings.HasPrefix(*v, "ATUALIZA_"):
		p.errs = append(p.errs, fmt.Errorf("%s: %s is atualiza's own variable for something else; name %s or a variable outside ATUALIZA_*", key, *v, k.env))
		return
	case strings.HasPrefix(*v, "VIGIA_CENTRAL_"):
		p.errs = append(p.errs, fmt.Errorf("%s: %s holds the central platform's token; name %s or another variable", key, *v, k.env))
		return
	}
	p.named(key, *v)
	p.f.set[key] = *v
}

// named refuses a variable another key already names (each secret needs its own variable).
func (p *fileParser) named(key, name string) {
	for _, o := range fileKeys {
		if o.key == key {
			continue
		}
		if v, ok := p.f.set[o.key]; ok && v == name && (o.secret || strings.HasSuffix(o.key, "token_env")) {
			p.errs = append(p.errs, fmt.Errorf("%s: %s is already named by %s; each secret needs its own variable", key, name, o.key))
			return
		}
	}
}

func keyByName(key string) (fileKey, bool) {
	for _, k := range fileKeys {
		if k.key == key {
			return k, true
		}
	}
	return fileKey{}, false
}

// fileHooks are the optional parts' sections (report.go: worker.vigia_central).
var fileHooks []func(y *configYAML, p *fileParser)

// parseSettings checks the settings' shape: empty values, list entries, variable names. The
// values are checked by the loaders (check).
func parseSettings(y *configYAML) (fileSettings, error) {
	p := &fileParser{f: fileSettings{set: map[string]string{}}}
	p.str("lang", y.Lang)
	p.str("timezone", y.Timezone)
	if w := y.Worker; w != nil {
		p.lst("worker.sources", " ", w.Sources, false)
		p.boolean("worker.infra", w.Infra, "yes", "no")
		p.boolean("worker.infra_api", w.InfraAPI, "yes", "no")
		p.str("worker.report", w.Report)
		p.str("worker.report_url", w.ReportURL)
		p.num("worker.max_chars", w.MaxChars)
		p.str("worker.upstream_ttl", w.UpstreamTTL)
		p.str("worker.monitors_file", w.MonitorsFile)
		p.secret("worker.push_url_env", w.PushURLEnv)
		p.secret("worker.github_token_env", w.GitHubTokenEnv)
		if k := w.K8s; k != nil {
			p.str("worker.k8s.gitlab", k.GitLab)
			p.str("worker.k8s.project", k.Project)
			p.str("worker.k8s.ref", k.Ref)
			p.str("worker.k8s.path", k.Path)
			p.secret("worker.k8s.token_env", k.TokenEnv)
		}
		if s := w.SSH; s != nil {
			p.str("worker.ssh.key_file", s.KeyFile)
			p.str("worker.ssh.known_hosts_file", s.KnownHostsFile)
		}
		if m := w.Mastodon; m != nil {
			p.str("worker.mastodon.url", m.URL)
			p.secret("worker.mastodon.token_env", m.TokenEnv)
			p.lst("worker.mastodon.notify_to", ",", m.NotifyTo, true)
		}
	}
	for _, h := range fileHooks {
		h(y, p)
	}
	if pn := y.Panel; pn != nil {
		p.str("panel.base_url", pn.BaseURL)
		p.str("panel.family", pn.Family)
		p.str("panel.site", pn.Site)
		p.str("panel.site_url", pn.SiteURL)
		p.str("panel.monitors_file", pn.MonitorsFile)
		if pn.Metrics.Listen != "" {
			p.f.set["panel.metrics.listen"] = pn.Metrics.Listen
		}
		if v := pn.Feedback.Show; v != nil {
			p.f.set["panel.feedback.show"] = strconv.FormatBool(*v)
		}
		if v := pn.Feedback.URL; v != "" {
			p.f.set["panel.feedback.url"] = v
		}
		if v := pn.Feedback.Help; v != "" {
			p.f.set["panel.feedback.help"] = v
		}
		if err := pn.Feedback.Check(); err != nil {
			p.errs = append(p.errs, fmt.Errorf("panel.%w", err))
		}
		if err := pn.Metrics.Check(); err != nil {
			p.errs = append(p.errs, fmt.Errorf("panel.%w", err))
		}
		if c := pn.Updates.Check; c != nil {
			p.f.set["panel.updates.check"] = strconv.FormatBool(*c)
		}
		p.lst("panel.trusted_proxies", ",", pn.TrustedProxies, true)
		for i, e := range pn.TrustedProxies { // goweb's error quotes the entry; say which one instead
			if _, err := auth.ParseProxies(e); err != nil {
				p.fail("panel.trusted_proxies", fmt.Sprintf("entry %d: an address or a CIDR range", i+1))
				break
			}
		}
		if a := pn.SignIn; a != nil {
			p.str("panel.sign_in.type", a.Type)
			p.str("panel.sign_in.providers_file", a.ProvidersFile)
			p.str("panel.sign_in.session_ttl", a.SessionTTL)
			p.str("panel.sign_in.sessions_file", a.SessionsFile)
			p.lst("panel.sign_in.global_admins", ",", a.GlobalAdmins, true)
			p.lst("panel.sign_in.roles", ",", a.Roles, true)
			for i, r := range a.Roles { // goweb's error names the role; say which entry instead
				if _, err := auth.ParseRoles(r); err != nil {
					p.fail("panel.sign_in.roles", fmt.Sprintf("entry %d: a role as Name or Name=admin|editor|viewer", i+1))
					break
				}
			}
			p.str("panel.sign_in.client_id", a.ClientID)
			p.secret("panel.sign_in.client_secret_env", a.ClientSecretEnv)
			if o := a.OIDC; o != nil {
				p.str("panel.sign_in.oidc.issuer", o.Issuer)
				p.lst("panel.sign_in.oidc.scopes", " ", o.Scopes, false)
				p.str("panel.sign_in.oidc.roles_claim", o.RolesClaim)
				p.str("panel.sign_in.oidc.org_roles_claim", o.OrgRolesClaim)
				p.str("panel.sign_in.oidc.roles_org", o.RolesOrg)
				p.boolean("panel.sign_in.oidc.end_session", o.EndSession, "on", "off")
				p.str("panel.sign_in.oidc.prompt", o.Prompt)
			}
			if m := a.Mastodon; m != nil {
				p.str("panel.sign_in.mastodon.instance", m.Instance)
			}
			if l := a.Local; l != nil {
				p.str("panel.sign_in.local.users_file", l.UsersFile)
				p.str("panel.sign_in.local.totp_level", l.TOTPLevel)
			}
		}
	}
	if len(p.errs) > 0 {
		return fileSettings{}, p.errs[0]
	}
	return p.f, nil
}

// loadedFile is atualiza.yaml as read: its lists and its settings.
type loadedFile struct {
	path  string
	files *Files
	set   fileSettings
}

// parseFile decodes atualiza.yaml once (strict) and checks its lists and its settings' shape.
func parseFile(name string, data []byte) (*loadedFile, error) {
	var y configYAML
	if err := confkit.Decode(data, &y); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	files, err := parseLists(name, &y)
	if err != nil {
		return nil, err
	}
	set, err := parseSettings(&y)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &loadedFile{path: name, files: files, set: set}, nil
}

// worker builds the worker's config from the file (getenv: where it runs and its secrets).
func (l *loadedFile) worker(getenv func(string) string) (*config, error) {
	get := l.set.view("worker", getenv)
	c, err := loadConfigFrom(get)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", l.path, fileError(err, "worker", l.set))
	}
	c.configFile, c.loaded, c.getenv = l.path, l.files, get
	return c, nil
}

// panel builds the panel's config from the file. The worker's checks run too: the panel never
// takes a file the worker refuses.
func (l *loadedFile) panel(getenv func(string) string) (webConfig, error) {
	if _, err := l.worker(getenv); err != nil {
		return webConfig{}, err
	}
	c, err := loadWebConfigFrom(l.set.view("panel", getenv))
	if err != nil {
		return c, fmt.Errorf("%s: %w", l.path, fileError(err, "panel", l.set))
	}
	return c, nil
}

var (
	varName = regexp.MustCompile(`\bATUALIZA_[A-Z0-9_]+\b`)
	// a quoted value in an error ("got %q"): never echoed, it could be a secret pasted under the
	// wrong key
	quotedValue = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// fileError says a loader's error in the file's words ("ATUALIZA_LANG: en or pt" → "lang: en or
// pt"), without a value: quoted ones, and the file's own longer values where an error repeats
// them unquoted (goweb's "open <providers_file>: ...").
func fileError(err error, scope string, set fileSettings) error {
	msg := err.Error()
	for _, k := range fileKeys {
		if v := set.set[k.key]; len(v) >= 8 && !strings.HasSuffix(k.key, "_env") && k.in(scope) {
			msg = strings.ReplaceAll(msg, v, "a value")
		}
	}
	msg = varName.ReplaceAllStringFunc(msg, func(v string) string {
		if k, ok := keyFor(v, scope); ok && !k.secret {
			return k.key
		}
		return v
	})
	return errors.New(quotedValue.ReplaceAllString(msg, "a value"))
}

// readFile is atualiza.yaml read once, without a last good copy (the command line, a dry run,
// `atualiza user`): it shows what the file says now.
func readFile(path string) (*loadedFile, error) {
	b, err := confkit.Read(path)
	if err != nil {
		return nil, fmt.Errorf("ATUALIZA_CONFIG %s: %w", path, err)
	}
	return parseFile(path, b)
}

// configEvery is how often the panel reads the file again (the worker reads it each tick);
// configSettle is confkit's wait before reading a changed file a second time (0: its default,
// 1 s; the tests turn it off).
var (
	configEvery  = 30 * time.Second
	configSettle time.Duration
)

// changedKeys are the keys of scope, outside the live ones, whose setting differs.
func changedKeys(a, b fileSettings, scope string) []string {
	var out []string
	for _, k := range fileKeys {
		if k.live || !k.in(scope) || slices.Contains(out, k.key) {
			continue
		}
		x, inX := a.set[k.key]
		y, inY := b.set[k.key]
		if x != y || inX != inY {
			out = append(out, k.key)
		}
	}
	return out
}

// startLog says where the settings came from.
func startLog(path string, st confkit.Status, set fileSettings, scope string) {
	if st.FromLastGood {
		log.Printf("config: %s refused (%v): running on the last good copy", path, st.Err)
		return
	}
	log.Printf("config: %s (%s), sets %s", path, st.Digest, strings.Join(set.keys(scope), ", "))
}

// panelLastGood is the panel's own last good copy, in the meta table: the worker keeps its copy
// in confkit's table (one row), and the panel's acceptance also depends on its own environment,
// so one could refuse a body the other saved.
type panelLastGood struct{ st *Store }

const panelLastGoodKey = "panel_config_last_good"

func (p panelLastGood) LoadLastGood() ([]byte, error) {
	v, err := p.st.Meta(panelLastGoodKey)
	if err != nil || v == "" {
		return nil, err
	}
	return []byte(v), nil
}

func (p panelLastGood) SaveLastGood(body []byte) error {
	return p.st.SetMeta(panelLastGoodKey, string(body))
}

// panelConfig is atualiza.yaml while the panel runs.
type panelConfig struct {
	rl      *confkit.Reloader[*loadedFile]
	started fileSettings

	mu      sync.Mutex
	pending []string
}

// openPanelConfig reads atualiza.yaml with the panel's last good copy: a start on a broken file
// starts on that copy, and says so.
func openPanelConfig(path string, st *Store) (*panelConfig, error) {
	parse := func(b []byte) (*loadedFile, error) {
		l, err := parseFile(path, b)
		if err != nil {
			return nil, err
		}
		_, err = l.panel(os.Getenv)
		return l, err
	}
	rl, err := confkit.NewReloader(path, confkit.Options{LastGood: panelLastGood{st}, Settle: configSettle}, parse)
	if err != nil {
		return nil, fmt.Errorf("ATUALIZA_CONFIG %s: %v", path, err)
	}
	l, _ := rl.Current()
	return &panelConfig{rl: rl, started: l.set}, nil
}

// applyConfig takes a new atualiza.yaml while the panel runs: lang at once, the rest named in the
// log as waiting for a restart. The reloader only hands over a file that passed the checks.
func (s *server) applyConfig(pc *panelConfig, l *loadedFile) {
	c, err := l.panel(os.Getenv)
	if err != nil { // the environment changed under the process: never, but say so
		log.Printf("config: new file not applied: %v", err)
		return
	}
	lang := c.lang
	s.lang.Store(&lang)
	_, st := pc.rl.Current()
	msg := fmt.Sprintf("config: %s (%s) applied: lang %s", st.Path, st.Digest, c.lang)
	p := changedKeys(pc.started, l.set, "panel")
	pc.mu.Lock()
	pc.pending = p
	pc.mu.Unlock()
	if len(p) > 0 {
		msg += "; restart to apply " + strings.Join(p, ", ")
	}
	log.Print(msg)
}

// liveLang is the language in force when the browser asks for neither pt nor en: the start's
// until a new file changes it.
func (s *server) liveLang() string {
	if l := s.lang.Load(); l != nil {
		return *l
	}
	return s.cfg.lang
}
