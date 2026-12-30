package main

import (
	"reflect"
	"testing"
)

// The expected values come from the Python triage script this replaces
// (versions.py of the upgrade skills): the same input must give the same verdict.
func TestClassify(t *testing.T) {
	cases := []struct {
		cur  string
		tags []string
		want Verdict
	}{
		{"1.2.3", []string{"1.2.4", "1.3.0", "2.0.0-rc1", "1.2.3"}, Verdict{StBehind, "1.3.0", "minor", ""}},
		{"1.2.3", []string{"1.2.3", "1.2.2"}, Verdict{StOK, "1.2.3", "", ""}},
		{"34-apache", []string{"34.0.2-apache", "34.0.1-apache", "35.0.0-apache", "34.0.2", "latest"}, Verdict{StFloating, "35.0.0-apache", "major", "34.0.2-apache"}},
		{"11.11", []string{"11.11.1", "11.11.0", "11.12", "12.0.1"}, Verdict{StFloating, "12.0.1", "major", "11.11.1"}},
		{"v2.5.0", []string{"v2.6.1", "v2.6.0", "v3.0.0-beta.1"}, Verdict{StBehind, "v2.6.1", "minor", ""}},
		{"11146-1", []string{"11248", "11146-2", "11146-1"}, Verdict{StBehind, "11248", "major", ""}},
		{"latest", []string{"latest", "1.4.2", "1.4", "nightly"}, Verdict{StLatest, "1.4.2", "", ""}},
		{"17", []string{"17.6", "17.5", "18.1", "17"}, Verdict{StFloating, "18.1", "major", "17.6"}},
		// not in versions.py: MinIO's and Silo's dated releases, each variant on its own
		{"RELEASE.2026-12-07T07-00-00Z-distroless", []string{"latest", "distroless", "RELEASE.2026-12-26T00-00-00Z-distroless", "RELEASE.2026-12-27T00-00-00Z", "RELEASE.2026-12-26T00-00-00Z-distroless-arm64"}, Verdict{StBehind, "RELEASE.2026-12-26T00-00-00Z-distroless", "patch", ""}},
		{"RELEASE.2026-12-26T00-00-00Z", []string{"RELEASE.2026-12-26T00-00-00Z", "RELEASE.2026-12-07T07-00-00Z"}, Verdict{StOK, "RELEASE.2026-12-26T00-00-00Z", "", ""}},
		// not in versions.py: the revision of an RKE2 or K3s release
		{"v1.37.4+rke2r1", []string{"v1.38.0-rc3+rke2r1", "v1.37.4+rke2r1", "v1.37.4-rc4+rke2r1", "v1.36.8+rke2r1"}, Verdict{StOK, "v1.37.4+rke2r1", "", ""}},
		{"v1.37.4+rke2r1", []string{"v1.37.4+rke2r2", "v1.37.4+rke2r1"}, Verdict{StBehind, "v1.37.4+rke2r2", "patch", ""}},
		{"v1.37.4+rke2r1", []string{"v1.38.0+rke2r2", "v1.37.5+rke2r1"}, Verdict{StBehind, "v1.38.0+rke2r2", "minor", ""}},
		{"v1.37.4+k3s1", []string{"v1.37.4+k3s2"}, Verdict{StBehind, "v1.37.4+k3s2", "patch", ""}},
		{"2026.5.1", []string{"2026.6.0", "2026.5.2"}, Verdict{StBehind, "2026.6.0", "minor", ""}},
		{"1.0", []string{"2.0.0", "1.0.1"}, Verdict{StFloating, "2.0.0", "major", "1.0.1"}},
		{"version-2026.5.1", []string{"version-2026.6.0", "version-2026.5.1"}, Verdict{StBehind, "version-2026.6.0", "minor", ""}},
		{"8.3.1", []string{"v8.3.2", "v8.4.0"}, Verdict{StBehind, "v8.4.0", "minor", ""}},
		{"1.2.3", nil, Verdict{StUnknown, "", "", ""}},
		{"weird", []string{"1.0.0"}, Verdict{StUnknown, "?", "", ""}},
		// not in versions.py: a build number next to semver, and a moving tag as the newest
		{"1.30.4", []string{"9536", "1.30.5", "1.30.4"}, Verdict{StBehind, "1.30.5", "patch", ""}},
		{"12.0.1", []string{"12.1", "12.1.0", "12.0.1"}, Verdict{StBehind, "12.1.0", "minor", ""}},
		{"stable-11248-2", []string{"stable-11248-3", "stable-11248-2", "stable-11000-5"}, Verdict{StBehind, "stable-11248-3", "patch", ""}},
		{"6.2-alpine", []string{"6.2.1-alpine", "7.4-alpine", "6.2-alpine"}, Verdict{StFloating, "6.2.1-alpine", "pin", "6.2.1-alpine"}},
		// not in versions.py: "_" between the numbers (pgbouncer's GitHub releases)
		{"1.24.1", []string{"pgbouncer_1_26_2", "pgbouncer_1_26_1", "pgbouncer_1_24_1"}, Verdict{StBehind, "pgbouncer_1_26_2", "minor", ""}},
		{"1.26.2", []string{"pgbouncer_1_26_2", "pgbouncer_1_26_1"}, Verdict{StOK, "pgbouncer_1_26_2", "", ""}},
	}
	for _, c := range cases {
		if got := classify(c.cur, c.tags); got != c.want {
			t.Errorf("classify(%q, %v) = %+v, want %+v", c.cur, c.tags, got, c.want)
		}
	}
}

func TestClassifyCustom(t *testing.T) {
	cases := []struct {
		cur  string
		tags []string
		want Verdict
	}{
		{"0.17.3-bolha-prod-2", []string{"v0.17.4", "v0.17.3", "v0.18.0-rc1"}, Verdict{StCustomBehind, "v0.17.4", "patch", ""}},
		{"20260118-01", []string{"2026.10.09", "2026.01.18"}, Verdict{StCustomBehind, "2026.10.09", "minor", ""}},
		{"1.0.1-bolha-3", []string{"v1.0.1"}, Verdict{StCustom, "v1.0.1", "", ""}},
		{"20260118-01", []string{"v1.2.0"}, Verdict{StCustomBehind, "v1.2.0", "?", ""}},
		{"x", []string{"v1"}, Verdict{StCustom, "?", "", ""}},
	}
	for _, c := range cases {
		if got := classifyCustom(c.cur, c.tags); got != c.want {
			t.Errorf("classifyCustom(%q, %v) = %+v, want %+v", c.cur, c.tags, got, c.want)
		}
	}
}

func TestSplitImage(t *testing.T) {
	cases := map[string][2]string{
		"nginx:1.31":                {"nginx", "1.31"},
		"nginx":                     {"nginx", "latest"},
		"ghcr.io/a/b:v1@sha256:abc": {"ghcr.io/a/b", "v1"},
		"ghcr.io/a/b@sha256:abc":    {"ghcr.io/a/b", "@digest"},
		"registry:5000/x/y":         {"registry:5000/x/y", "latest"},
		"registry:5000/x/y:2":       {"registry:5000/x/y", "2"},
	}
	for img, want := range cases {
		n, tg := splitImage(img)
		if [2]string{n, tg} != want {
			t.Errorf("splitImage(%q) = %q %q, want %v", img, n, tg, want)
		}
	}
}

func TestWhere(t *testing.T) {
	rules, err := parseRulesString(`
# comment
lscr.io/linuxserver/*         hub     linuxserver/{name}
codeberg.org/forgejo/forgejo  gitea   https://codeberg.org|forgejo/forgejo
reg.example/images/elk        build   github elk-zone/elk
reg.example/*                 custom
excalidraw/excalidraw         latest-only
`)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Rule{
		"lscr.io/linuxserver/freshrss": {Pattern: "lscr.io/linuxserver/*", Kind: "hub", Target: "linuxserver/freshrss"},
		"codeberg.org/forgejo/forgejo": {Pattern: "codeberg.org/forgejo/forgejo", Kind: "gitea", Target: "https://codeberg.org|forgejo/forgejo"},
		"reg.example/images/elk":       {Pattern: "reg.example/images/elk", Kind: "build", Build: "github", Target: "elk-zone/elk"},
		"reg.example/images/other":     {Pattern: "reg.example/*", Kind: "custom"},
		"excalidraw/excalidraw":        {Pattern: "excalidraw/excalidraw", Kind: "latest-only"},
		"ghcr.io/owner/repo/sub":       {Pattern: "ghcr.io/owner/repo/sub", Kind: "github", Target: "owner/repo"},
		"nextcloud":                    {Pattern: "nextcloud", Kind: "hub", Target: "nextcloud"},
		"docker.io/wasimaster/13ft":    {Pattern: "docker.io/wasimaster/13ft", Kind: "hub", Target: "wasimaster/13ft"},
		"docker.io/library/redis":      {Pattern: "docker.io/library/redis", Kind: "hub", Target: "redis"},
	}
	for name, want := range cases {
		if got := where(rules, name); !reflect.DeepEqual(got, want) {
			t.Errorf("where(%q) = %+v, want %+v", name, got, want)
		}
	}
	for _, bad := range []string{"x hub", "x nope y", "x gitea https://no-repo", "x custom extra", "x build github"} {
		if _, err := parseRulesString(bad); err == nil {
			t.Errorf("rules %q: want an error", bad)
		}
	}
}
