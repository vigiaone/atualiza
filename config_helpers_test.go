package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// fileFromEnv writes the settings of 0.x's variables (as getenv holds them) as atualiza.yaml,
// for scope ("worker" or "panel": which of the two monitors_file keys ATUALIZA_MONITORS
// becomes). A secret stays in the environment, so its *_env key is left out. A file needs
// worker.sources (every process checks the worker's part): watch when the variables have none.
func fileFromEnv(t *testing.T, scope string, getenv func(string) string) []byte {
	t.Helper()
	root := map[string]any{}
	for _, k := range fileKeys {
		v := strings.TrimSpace(getenv(k.env))
		if k.secret || v == "" || !k.in(scope) {
			continue
		}
		var val any = v
		switch k.key {
		case "worker.sources", "panel.sign_in.oidc.scopes":
			val = strings.Fields(v)
		case "worker.mastodon.notify_to", "panel.trusted_proxies", "panel.sign_in.global_admins", "panel.sign_in.roles":
			val = strings.Split(v, ",")
		case "worker.max_chars":
			n, err := strconv.Atoi(v)
			if err != nil {
				t.Fatalf("%s: %v", k.env, err)
			}
			val = n
		case "worker.infra", "worker.infra_api":
			val = v == "yes"
		case "panel.sign_in.oidc.end_session":
			val = v == "on"
		}
		m := root
		parts := strings.Split(k.key, ".")
		for _, p := range parts[:len(parts)-1] {
			next, ok := m[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				m[p] = next
			}
			m = next
		}
		m[parts[len(parts)-1]] = val
	}
	w, _ := root["worker"].(map[string]any)
	if w == nil {
		w = map[string]any{}
		root["worker"] = w
	}
	if _, ok := w["sources"]; !ok {
		w["sources"] = []string{"watch"}
	}
	b, err := yaml.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// useFileFromEnv moves the settings this test set as variables into atualiza.yaml (in dir),
// names it in ATUALIZA_CONFIG and clears the variables, as an operator adopting 1.0 does.
// extra is appended to the file (lists).
func useFileFromEnv(t *testing.T, dir, scope, extra string) string {
	t.Helper()
	b := fileFromEnv(t, scope, os.Getenv)
	p := filepath.Join(dir, "atualiza.yaml")
	if err := os.WriteFile(p, append(b, extra...), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range fileKeys {
		if !k.secret {
			t.Setenv(k.env, "")
		}
	}
	for _, v := range formerLists {
		t.Setenv(v, "")
	}
	t.Setenv("ATUALIZA_CONFIG", p)
	return p
}

// withFileFromEnv runs fn with the variables this test set moved into atualiza.yaml, then puts
// them back (a test that changes the variables between calls).
func withFileFromEnv(t *testing.T, scope string, fn func()) {
	t.Helper()
	saved := map[string]string{}
	for _, k := range append(append([]string{"ATUALIZA_CONFIG"}, formerLists...), envNames()...) {
		saved[k] = os.Getenv(k)
	}
	useFileFromEnv(t, t.TempDir(), scope, "")
	fn()
	for k, v := range saved {
		os.Setenv(k, v)
	}
}

func envNames() []string {
	var out []string
	for _, k := range fileKeys {
		out = append(out, k.env)
	}
	return out
}
