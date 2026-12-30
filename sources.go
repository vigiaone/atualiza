package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Item is one running image somewhere: a container in a Kubernetes app, or on a host.
type Item struct {
	Source    string  `json:"source"`              // k8s (Git) | ssh (probe) | watch (file) | web (page) | kube (kubeconfig)
	Where     string  `json:"where"`               // k8s: app; ssh: host or host/guest
	Namespace string  `json:"namespace,omitempty"` // k8s
	Container string  `json:"container,omitempty"` // ssh: container name
	Compose   string  `json:"compose,omitempty"`   // ssh: compose working dir
	Image     string  `json:"image"`
	Tag       string  `json:"tag"`
	Data      string  `json:"data,omitempty"` // "db", "pvc", "db,pvc": the app keeps state
	Infra     bool    `json:"infra,omitempty"`
	Quiet     bool    `json:"quiet,omitempty"` // infrastructure under worker.infra_api: only the API lists it
	Verdict   Verdict `json:"verdict"`

	watch *Rule // watch entries: where their releases live
}

// Supporting images (databases, caches, base images): left out unless asked for.
var infraRE = regexp.MustCompile(`(^|/)(redis|memcached|valkey|nginx|busybox|postgres|mariadb|mysql|mongo|rabbitmq|minio|clamav|imaginary|coturn|solr|elasticsearch|opensearch|meilisearch|pictrs|alpine|curlimages)(:|@|$)`)

var dbRE = regexp.MustCompile(`(?i)image:\s*\S*(postgres|mariadb|mysql|mongo)\S*|DATABASE_UR[LI]|DATASOURCE|POSTGRESDB|DB_HOST|POSTGRES_HOST|MYSQL_HOST|MONGO_URI|MONGODB_URI`)

// [ \t]*, not \s*: an "image:" block (Helm values) must not swallow the next line
var imageRE = regexp.MustCompile(`image:[ \t]*['"]?([^\s'"]+)`)
var nsRE = regexp.MustCompile(`namespace:\s*([a-z0-9-]+)`)

// --- k8s: manifests in a GitLab repository --------------------------------------

// K8sRepo reads <Path>/<app>/deployment.yaml from a GitLab project, in one archive
// download: no cluster credentials needed, only read access to the repository.
type K8sRepo struct {
	HTTP    *http.Client
	GitLab  string // https://gitlab.example.org
	Project string // group/k8s-config
	Ref     string // main
	Path    string // apps
	Token   string // only for a private project
	UA      string
}

func (k *K8sRepo) Items(ctx context.Context) ([]Item, error) {
	files, err := k.fetch(ctx)
	if err != nil {
		return nil, err
	}
	return k8sItems(files), nil
}

func (k *K8sRepo) fetch(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	u := fmt.Sprintf("%s/api/v4/projects/%s/repository/archive.tar.gz?sha=%s&path=%s",
		strings.TrimRight(k.GitLab, "/"), url.PathEscape(k.Project), url.QueryEscape(k.Ref), url.QueryEscape(k.Path))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", k.UA)
	if k.Token != "" {
		// Go keeps Authorization on a redirect to the same host name, even to http:// or
		// another port; k8sRedirect (below) refuses those hops so the token never follows.
		req.Header.Set("Authorization", "Bearer "+k.Token)
	}
	hc := *k.HTTP // a copy: the round's client also serves upstreams that redirect elsewhere
	hc.CheckRedirect = k8sRedirect
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &k8sStatusError{resp.StatusCode}
	}
	files, err := readManifests(io.LimitReader(resp.Body, 64<<20), k.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errK8sArchive, err)
	}
	return files, nil
}

// k8sStatusError: the GitLab answered the archive request with another status than 200.
type k8sStatusError struct{ code int }

func (e *k8sStatusError) Error() string { return fmt.Sprintf("gitlab archive: status %d", e.code) }

// errK8sArchive: the GitLab answered 200 with something that is not a gzip tar of manifests.
var errK8sArchive = errors.New("gitlab archive: not a manifest archive")

// errK8sRedirect: a redirect that k8sRedirect refused.
var errK8sRedirect = errors.New("gitlab archive: redirect refused")

// k8sNote is what a failed fetch shows on the Sources page, in the report and in the API
// (any signed-in user reads them): short and generic, so the worker can't be used to tell a
// closed port from a plain-HTTP or an untrusted TLS service. The whole error goes to the log.
func k8sNote(err error) string {
	var st *k8sStatusError
	switch {
	case strings.Contains(err.Error(), "not a public address"):
		return "the GitLab address is not a public address"
	case errors.As(err, &st):
		return fmt.Sprintf("the GitLab answered with status %d", st.code)
	case errors.Is(err, errK8sRedirect):
		return "the GitLab redirected to another address (refused)"
	case errors.Is(err, errK8sArchive):
		return "the GitLab answered with an error"
	}
	return "could not reach the GitLab"
}

// k8sRedirect: the GitLab archive request follows a redirect only over https to the exact
// host (and port) it started at, so the token is never sent in the clear or to another host.
func k8sRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("%w: too many redirects", errK8sRedirect)
	}
	if req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
		return fmt.Errorf("%w: to %s://%s", errK8sRedirect, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// readManifests: "<app>/<file>.yaml" -> content, from a GitLab archive whose entries
// look like "<project>-<ref>-<sha>/<path>/<app>/<file>".
func readManifests(r io.Reader, base string) (map[string]string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	out := map[string]string{}
	marker := "/" + strings.Trim(base, "/") + "/"
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		i := strings.Index(h.Name, marker)
		if i < 0 {
			continue
		}
		rel := h.Name[i+len(marker):] // app/file.yaml
		if strings.Count(rel, "/") != 1 || !(strings.HasSuffix(rel, ".yaml") || strings.HasSuffix(rel, ".yml")) {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(tr, 4<<20))
		if err != nil {
			return nil, err
		}
		out[rel] = string(b)
	}
}

// k8sItems: one item per distinct image of each app's deployment.yaml.
func k8sItems(files map[string]string) []Item {
	apps := map[string]bool{}
	for rel := range files {
		apps[path.Dir(rel)] = true
	}
	names := make([]string, 0, len(apps))
	for a := range apps {
		names = append(names, a)
	}
	sort.Strings(names)
	var out []Item
	for _, app := range names {
		dep, ok := files[app+"/deployment.yaml"]
		if !ok {
			continue
		}
		var all strings.Builder
		for rel, body := range files {
			if path.Dir(rel) == app && path.Base(rel) != "ci.yml" {
				all.WriteString(body)
			}
		}
		text := all.String()
		var data []string
		if dbRE.MatchString(text) {
			data = append(data, "db")
		}
		if strings.Contains(text, "PersistentVolumeClaim") || strings.Contains(text, "persistentVolumeClaim") {
			data = append(data, "pvc")
		}
		ns := ""
		if m := nsRE.FindStringSubmatch(dep); m != nil {
			ns = m[1]
		}
		seen := map[string]bool{}
		for _, m := range imageRE.FindAllStringSubmatch(dep, -1) {
			img := m[1]
			if seen[img] {
				continue
			}
			seen[img] = true
			name, tg := splitImage(img)
			out = append(out, Item{Source: "k8s", Where: app, Namespace: ns, Image: name, Tag: tg,
				Data: strings.Join(data, ","), Infra: infraRE.MatchString(img)})
		}
		out = append(out, helmChartItems(app, ns, dep)...)
	}
	return out
}

// helmPrefix names the items that are Helm charts, not images ("helm/falco").
const helmPrefix = "helm/"

var (
	helmKindRE    = regexp.MustCompile(`(?m)^kind:\s*HelmChart\s*$`)
	helmChartRE   = regexp.MustCompile(`(?m)^  chart:\s*['"]?([^\s'"]+)`)
	helmVersionRE = regexp.MustCompile(`(?m)^  version:\s*['"]?([^\s'"]+)`)
)

// helmChartItems: one item per HelmChart (the RKE2/k3s helm-controller kind) in a
// deployment.yaml. The chart's version is pinned in spec, two spaces in, and there is
// no image line to read: without this, an app installed from a chart is never checked.
func helmChartItems(app, ns, dep string) []Item {
	var out []Item
	for _, doc := range strings.Split(dep, "\n---") {
		if !helmKindRE.MatchString(doc) {
			continue
		}
		spec := doc
		if i := strings.Index(doc, "\nspec:"); i >= 0 {
			spec = doc[i:]
		}
		m := helmChartRE.FindStringSubmatch(spec)
		if m == nil {
			continue
		}
		chart := m[1][strings.LastIndex(m[1], "/")+1:]
		v := ""
		if mv := helmVersionRE.FindStringSubmatch(spec); mv != nil {
			v = mv[1]
		}
		if t := helmTargetNSRE.FindStringSubmatch(spec); t != nil {
			ns = t[1]
		}
		out = append(out, Item{Source: "k8s", Where: app, Namespace: ns, Image: helmPrefix + chart, Tag: v})
	}
	return out
}

var helmTargetNSRE = regexp.MustCompile(`(?m)^  targetNamespace:\s*([a-z0-9-]+)`)

// --- ssh: what the probe on each host reports -------------------------------------

// probeItems parses the probe's output: one line per container,
// "guest|container|image|compose project|compose dir|service|status".
// "guest" is "-" for the host itself. Lines starting with "##" are notes.
func probeItems(host, out string) (items []Item, notes []string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if n, ok := strings.CutPrefix(line, "##"); ok {
			notes = append(notes, host+": "+n)
			continue
		}
		f := strings.Split(line, "|")
		if len(f) < 7 {
			continue
		}
		guest, ctr, img, dir := f[0], f[1], f[2], f[4]
		if strings.HasPrefix(img, "sha256:") {
			continue // container started from an image id: nothing to compare
		}
		where := host
		if guest != "-" && guest != "" {
			where = host + "/" + guest
		}
		name, tg := splitImage(img)
		out := Item{Source: "ssh", Where: where, Container: ctr, Compose: dir, Image: name, Tag: tg,
			Infra: infraRE.MatchString(img)}
		items = append(items, out)
	}
	return items, notes
}
