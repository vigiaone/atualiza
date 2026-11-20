package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Sources set on the page (Settings → Sources). The Kubernetes manifests in a GitLab
// repository can be set here and win over ATUALIZA_K8S_*; its token, when the repository
// is private, is the gitlab@<host> credential. The SSH probe stays configured on the host
// (setup.sh): the page lists its targets and how the last round went, read-only.

// GitSource is the Kubernetes manifests source as set on the page.
type GitSource struct {
	Enabled bool      `json:"enabled"`
	GitLab  string    `json:"gitlab"` // https://gitlab.example.org
	Project string    `json:"project"`
	Ref     string    `json:"ref"`
	Path    string    `json:"path"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
}

var gitPathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

// Validate checks every field (the worker checks again before using it).
func (g GitSource) Validate() error {
	if !g.Enabled {
		return nil
	}
	u, err := url.Parse(g.GitLab)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return fmt.Errorf("gitlab: an https://host address")
	}
	for _, v := range []string{g.Project, g.Ref, g.Path} {
		if !gitPathRE.MatchString(v) || strings.Contains(v, "..") || len(v) > 200 {
			return fmt.Errorf("project, branch and directory: letters, digits, . _ - and /")
		}
	}
	if !strings.Contains(g.Project, "/") {
		return fmt.Errorf("project: group/name")
	}
	return nil
}

// GitSource is the one saved on the page (ok=false: none, the environment's applies).
func (s *Store) GitSource() (GitSource, bool, error) {
	var g GitSource
	ok, err := s.getJSON("source_git", &g)
	return g, ok, err
}

// SaveGitSource keeps it.
func (s *Store) SaveGitSource(g GitSource) error { return s.putJSON(s.db, "source_git", g) }

// withPageSources returns the config with the sources set on the page applied.
func withPageSources(c *config, st *Store) *config {
	g, ok, err := st.GitSource()
	if err != nil || !ok || g.Validate() != nil {
		return c
	}
	cp := *c
	cp.sources = map[string]bool{}
	for k, v := range c.sources {
		cp.sources[k] = v
	}
	if g.Enabled {
		cp.sources["k8s"] = true
		gitlab := strings.TrimRight(g.GitLab, "/")
		if hostOf(gitlab) != hostOf(c.k8sGitLab) || hostOf(gitlab) == "" {
			// the environment's token belongs to the environment's GitLab: never send it to
			// a host set on the page (that one uses its own gitlab@<host> credential)
			cp.k8sToken = ""
		}
		cp.k8sGitLab, cp.k8sProject, cp.k8sRef, cp.k8sPath = gitlab, g.Project, g.Ref, g.Path
	} else {
		delete(cp.sources, "k8s")
	}
	return &cp
}

// hostOf is the lower-case host of an https base URL ("" otherwise).
func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" {
		return ""
	}
	return strings.ToLower(u.Host)
}

// sourcesSeen is what the worker tells the page about its sources (nothing secret): the
// Git source in use (from the page or the environment), the SSH targets and their skip lines.
type sourcesSeen struct {
	Git       GitSource `json:"git"`
	GitOrigin string    `json:"git_origin"` // page | env | none
	SSH       []Target  `json:"ssh"`
	Skips     []Skip    `json:"skips,omitempty"` // skip lines of the targets file
}

func (w *worker) publishSources() {
	c := withPageSources(w.cfg, w.st)
	seen := sourcesSeen{GitOrigin: "none"}
	if c.sources["k8s"] {
		seen.Git = GitSource{Enabled: true, GitLab: c.k8sGitLab, Project: c.k8sProject, Ref: c.k8sRef, Path: c.k8sPath}
		seen.GitOrigin = "env"
		if _, ok, _ := w.st.GitSource(); ok {
			seen.GitOrigin = "page"
		}
	}
	if c.sources["ssh"] && c.sshTargets != "" {
		if f, err := os.Open(filepath.Clean(c.sshTargets)); err == nil { // #nosec G304 -- operator's configuration
			seen.SSH, seen.Skips, _ = parseTargetsFile(f)
			f.Close()
		}
	}
	if err := w.st.putJSON(w.st.db, "sources_seen", seen); err != nil {
		log.Printf("sources: %v", err)
	}
}
