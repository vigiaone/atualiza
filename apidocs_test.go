package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
	"gitlab.gutocarvalho.net/open/base/goweb/apidocs"
)

// TestAPIDocsPage: the API page shows the documentation to everyone; signed in, a viewer
// makes a read token there that reads the API and holds no write scope (goweb 0014).
func TestAPIDocsPage(t *testing.T) {
	ts, _, _ := monitorsServer(t)
	anon := &http.Client{Transport: ts.Client().Transport}
	code, body := get(t, anon, ts.URL+"/api-docs")
	if code != 200 || !strings.Contains(body, `href="/login?next=/api-docs"`) || strings.Contains(body, "<form method") {
		t.Fatalf("signed out: %d", code)
	}
	d, err := api.ReadDocs(openapiDoc)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range d.Operations {
		if !strings.Contains(body, string(apidocs.Path(o.Path))) {
			t.Errorf("the page misses %s %s", o.Method, o.Path)
		}
	}
	for _, bad := range []string{"<script>", "<style", " style=", " onclick="} {
		if strings.Contains(body, bad) {
			t.Errorf("inline %q", bad)
		}
	}
	c := signedIn(t, ts, "vi")
	if _, body := get(t, c, ts.URL+"/release-notes"); !strings.Contains(body, `href="/api-docs"`) {
		t.Error("the menu has no API link")
	}
	_, body = post(t, c, ts.URL+"/api-docs", url.Values{"action": {"create"}, "name": {"script"}, "days": {"7"}})
	tok := regexp.MustCompile(`atualiza_[0-9a-f]{16}_[A-Za-z0-9_-]+`).FindString(body)
	if tok == "" {
		t.Fatal("no token on the page")
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/items", tok); code != 200 {
		t.Fatalf("the token reads: %d", code)
	}
	if code, _ := apiDo(t, ts, "POST", ts.URL+"/api/v1/runs", tok, "{}"); code != 403 {
		t.Fatalf("a web token writes: %d", code)
	}
}
