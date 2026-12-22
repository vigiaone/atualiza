package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

// The settings readers of 0.16.3 (git show 0.16.3:main.go, web.go, report.go), kept verbatim
// but for getenv in place of os.Getenv and the three text files (never set in production, and
// gone in 1.0): what 1.0 builds from atualiza.yaml is compared with what these built from the
// environment (config_settings_test.go). Never change them to make a test pass.

func v016env(getenv func(string) string, k, def string) string {
	if v := getenv(k); v != "" {
		return v
	}
	return def
}

func v016LoadConfig(getenv func(string) string) (*config, error) {
	env := func(k, def string) string { return v016env(getenv, k, def) }
	c := &config{
		sources:       map[string]bool{},
		infra:         env("ATUALIZA_INFRA", "no") == "yes",
		dataDir:       env("ATUALIZA_DATA", "/data"),
		lang:          env("ATUALIZA_LANG", "en"),
		pushURL:       env("ATUALIZA_PUSH_URL", ""),
		ghToken:       env("ATUALIZA_GITHUB_TOKEN", ""),
		k8sGitLab:     env("ATUALIZA_K8S_GITLAB", ""),
		k8sProject:    env("ATUALIZA_K8S_PROJECT", ""),
		k8sRef:        env("ATUALIZA_K8S_REF", "main"),
		k8sPath:       env("ATUALIZA_K8S_PATH", "apps"),
		k8sToken:      env("ATUALIZA_K8S_TOKEN", ""),
		sshKey:        env("ATUALIZA_SSH_KEY", ""),
		sshKnownHosts: env("ATUALIZA_SSH_KNOWN_HOSTS", ""),
		configFile:    env("ATUALIZA_CONFIG", ""),
		monitorsFile:  env("ATUALIZA_MONITORS", ""),
		mastoURL:      env("ATUALIZA_MASTODON_URL", ""),
		mastoToken:    env("ATUALIZA_MASTODON_TOKEN", ""),
		notifyTo:      env("ATUALIZA_NOTIFY_TO", ""),
		reportURL:     env("ATUALIZA_REPORT_URL", env("ATUALIZA_BASE_URL", "")),
	}
	mc, err := strconv.Atoi(env("ATUALIZA_MAX_CHARS", "1200"))
	if err != nil || mc < 200 {
		return nil, fmt.Errorf("ATUALIZA_MAX_CHARS: a number of characters, at least 200")
	}
	c.maxChars = mc
	for _, s := range strings.Fields(env("ATUALIZA_SOURCES", "")) {
		if s != "k8s" && s != "ssh" && s != "watch" {
			return nil, fmt.Errorf("ATUALIZA_SOURCES: unknown source %q (k8s, ssh, watch)", s)
		}
		c.sources[s] = true
	}
	if len(c.sources) == 0 {
		return nil, fmt.Errorf("ATUALIZA_SOURCES is empty: set k8s, ssh and/or watch")
	}
	if c.sources["k8s"] && (c.k8sGitLab == "" || c.k8sProject == "") {
		return nil, fmt.Errorf("source k8s needs ATUALIZA_K8S_GITLAB and ATUALIZA_K8S_PROJECT")
	}
	if c.sources["ssh"] && (c.configFile == "" || c.sshKey == "" || c.sshKnownHosts == "") {
		return nil, fmt.Errorf("source ssh needs ATUALIZA_SSH_KEY, ATUALIZA_SSH_KNOWN_HOSTS and the targets (ATUALIZA_CONFIG or ATUALIZA_SSH_TARGETS)")
	}
	if c.sources["watch"] && c.configFile == "" {
		return nil, fmt.Errorf("source watch needs ATUALIZA_CONFIG or ATUALIZA_WATCH")
	}
	if c.loc, err = time.LoadLocation(env("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return nil, fmt.Errorf("ATUALIZA_TIMEZONE: %w", err)
	}
	if err := c.parseReport(env("ATUALIZA_REPORT", "daily 9")); err != nil {
		return nil, err
	}
	if c.cacheTTL, err = time.ParseDuration(env("ATUALIZA_UPSTREAM_TTL", "6h")); err != nil || c.cacheTTL < 0 {
		return nil, fmt.Errorf("ATUALIZA_UPSTREAM_TTL: a duration like 6h (0 = no cache)")
	}
	if _, ok := texts[c.lang]; !ok {
		return nil, fmt.Errorf("ATUALIZA_LANG: %q (en, pt)", c.lang)
	}
	return c, nil
}

func v016LoadWebConfig(getenv func(string) string) (webConfig, error) {
	env := func(k, def string) string { return v016env(getenv, k, def) }
	c := webConfig{
		listen:         env("ATUALIZA_LISTEN", ":8080"),
		dataDir:        env("ATUALIZA_DATA", "/data"),
		auditDir:       env("ATUALIZA_AUDIT_DIR", env("ATUALIZA_DATA", "/data")),
		lang:           env("ATUALIZA_LANG", "en"),
		family:         env("ATUALIZA_FAMILY", "bolha"),
		site:           env("ATUALIZA_SITE", "bolha.io"),
		siteURL:        env("ATUALIZA_SITE_URL", "https://bolha.io"),
		trustedProxies: getenv("ATUALIZA_TRUSTED_PROXIES"), // api.go read it from the environment
	}
	c.monitorsFile = env("ATUALIZA_MONITORS", filepath.Join(c.auditDir, "monitors.json"))
	var err error
	withInstance := func(k string) string {
		if k == "ATUALIZA_INSTANCE" && getenv(k) == "" {
			return getenv("ATUALIZA_MASTODON_URL")
		}
		return getenv(k)
	}
	if c.auth, err = auth.FromEnv("ATUALIZA", withInstance, c.auditDir); err != nil {
		return c, err
	}
	if c.loc, err = time.LoadLocation(env("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return c, fmt.Errorf("ATUALIZA_TIMEZONE: %w", err)
	}
	if _, ok := texts[c.lang]; !ok {
		return c, fmt.Errorf("ATUALIZA_LANG: %q (en, pt)", c.lang)
	}
	if c.family != "bolha" && c.family != "gcn" {
		return c, fmt.Errorf("ATUALIZA_FAMILY: %q (bolha, gcn)", c.family)
	}
	return c, nil
}
