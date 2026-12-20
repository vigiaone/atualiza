package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A GitLab address set on the page is fetched through the public-only dial control: an
// internal address is refused before any connection, and what every signed-in user reads
// (the round's notes) is a short message, without the address or the Go error.
func TestPageGitSourceInternalAddressRefused(t *testing.T) {
	var hits atomic.Int32
	internal := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer internal.Close()

	dir := testDir(t)
	base := &config{
		sources: map[string]bool{"k8s": true}, dataDir: dir, lang: "en", loc: time.UTC, noReport: true, cacheTTL: time.Hour,
		k8sGitLab: "https://gitlab.example", k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps",
	}
	st, err := storeFor(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g := GitSource{Enabled: true, GitLab: internal.URL, Project: "g/p", Ref: "main", Path: "apps"}
	if err := g.Validate(); err != nil {
		t.Fatalf("the page accepts %s: %v", internal.URL, err)
	}
	if err := st.SaveGitSource(g); err != nil {
		t.Fatal(err)
	}
	c := withPageSources(base, st)
	if !c.k8sPublicOnly {
		t.Fatal("a GitLab host set on the page is not public-only")
	}
	_, err = run(context.Background(), c, st, roundOpts{})
	if err == nil {
		t.Fatal("the round fetched from an internal address")
	}
	if hits.Load() != 0 {
		t.Fatal("the worker connected to the internal address")
	}
	msg := err.Error()
	if !strings.Contains(msg, "k8s: the GitLab address is not a public address") {
		t.Fatalf("note: %s", msg)
	}
	for _, leak := range []string{"127.0.0.1", "dial tcp", "refusing", "api/v4"} {
		if strings.Contains(msg, leak) {
			t.Fatalf("the note shows %q: %s", leak, msg)
		}
	}
}

// The operator's ATUALIZA_K8S_GITLAB (the file or the environment) is trusted: an internal
// GitLab keeps working, also when the page names that same host.
func TestFileGitSourceInternalAddressKept(t *testing.T) {
	w := newWorld(t) // 127.0.0.1
	c := &config{
		sources: map[string]bool{"k8s": true}, dataDir: testDir(t), lang: "en", loc: time.UTC, noReport: true, cacheTTL: time.Hour,
		k8sGitLab: w.srv.URL, k8sProject: "group/k8s-config", k8sRef: "main", k8sPath: "apps",
		mastoURL: w.srv.URL, mastoToken: "bot-token", notifyTo: "guto",
	}
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	st, err := storeFor(c, true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if withPageSources(c, st).k8sPublicOnly {
		t.Fatal("the environment's GitLab is public-only")
	}
	out, err := run(context.Background(), c, st, roundOpts{dry: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "k8s:") {
		t.Fatalf("the environment's internal GitLab failed: %s", out)
	}

	// the page naming the environment's host (any case) stays trusted
	ps, err := openStore(":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	ps.SaveGitSource(GitSource{Enabled: true, GitLab: "https://GitLab.example", Project: "g/other", Ref: "main", Path: "apps"})
	if withPageSources(&config{sources: map[string]bool{}, k8sGitLab: "https://gitlab.example"}, ps).k8sPublicOnly {
		t.Fatal("the page naming the environment's host is public-only")
	}
}

// The notes never carry the Go error: closed port, plain HTTP and untrusted TLS all read the same.
func TestK8sNoteIsGeneric(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New(`Get "https://10.0.0.5:6379/api/v4/x": dial tcp 10.0.0.5:6379: connect: connection refused`), "could not reach the GitLab"},
		{errors.New(`Get "https://10.0.0.5:80/api/v4/x": http: server gave HTTP response to HTTPS client`), "could not reach the GitLab"},
		{errors.New(`Get "https://10.0.0.5/api/v4/x": tls: failed to verify certificate: x509: certificate signed by unknown authority`), "could not reach the GitLab"},
		{fmt.Errorf("get: %w", context.DeadlineExceeded), "could not reach the GitLab"},
		{errors.New(`dial tcp 10.0.0.5:443: refusing to connect to 10.0.0.5: not a public address`), "the GitLab address is not a public address"},
		{&k8sStatusError{404}, "the GitLab answered with status 404"},
		{fmt.Errorf("%w: gzip: invalid header", errK8sArchive), "the GitLab answered with an error"},
		{fmt.Errorf("Get x: %w", fmt.Errorf("%w: to http://h", errK8sRedirect)), "the GitLab redirected to another address (refused)"},
	} {
		if got := k8sNote(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}
