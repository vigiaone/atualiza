package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestGitHubLargeReleases: a project whose 30 latest releases don't fit in what is read is asked
// for fewer, and one that never fits is an error, not an empty list.
func TestGitHubLargeReleases(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		asked = append(asked, r.URL.Query().Get("per_page"))
		size := 700 << 10
		if strings.HasPrefix(r.URL.Path, "/repos/acme/huge/") {
			size = 5 << 20
		}
		rs := make([]map[string]any, n)
		for i := range rs {
			rs[i] = map[string]any{"body": strings.Repeat("a", size), "tag_name": "v2.7." + strconv.Itoa(50-i)}
		}
		_ = json.NewEncoder(w).Encode(rs)
	}))
	defer srv.Close()
	u := &Upstream{HTTP: srv.Client(), GitHub: srv.URL}
	tags, err := u.Tags(context.Background(), "github", "acme/vault")
	if err != nil || len(tags) != 10 || tags[0] != "v2.7.50" || strings.Join(asked, ",") != "30,10" {
		t.Errorf("tags %v, err %v, asked %v", tags, err, asked)
	}
	if tags, err := u.Tags(context.Background(), "github", "acme/huge"); !errors.Is(err, errTooLarge) || len(tags) != 0 {
		t.Errorf("never fits: %v %v", tags, err)
	}
}

// TestUpstreamLogHasNoCredential: the line that says why an upstream could not be read never
// carries a user, a password or a query from the operator's address.
func TestUpstreamLogHasNoCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	addr := strings.TrimPrefix(srv.URL, "http://")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	for _, down := range []bool{false, true} {
		if down {
			srv.Close() // the client's own error names the address too
		}
		for _, k := range []struct{ kind, target string }{
			{"gitea", "http://bob:s3cr@et@" + addr + "|a/b"}, {"gitlab", "http://bob:s3cr@et@" + addr + "|a/b"},
			{"helm", "http://bob:s3cr@et@" + addr + "/charts?token=t0ken|app"},
		} {
			u := &Upstream{HTTP: srv.Client()}
			if _, err := u.Tags(context.Background(), k.kind, k.target); err == nil {
				t.Errorf("%s: no error", k.kind)
			}
		}
	}
	out := buf.String()
	for _, bad := range []string{"bob", "s3cr", "et@", "t0ken"} {
		if strings.Contains(out, bad) {
			t.Errorf("the log shows %q:\n%s", bad, out)
		}
	}
	if strings.Count(out, "upstream ") != 6 || !strings.Contains(out, addr) {
		t.Errorf("log: %s", out)
	}
}
