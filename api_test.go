package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
)

func apiGet(t *testing.T, ts interface{ Client() *http.Client }, url, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s: not JSON (%d): %s", url, resp.StatusCode, b)
	}
	return resp.StatusCode, v
}

// openapi.yaml lists exactly the routes served; every route but the document needs a token.
func TestAPIContract(t *testing.T) {
	ts, _, dir := webServer(t, "Sábios")
	// the routes as registered, read from a fresh mux (the guard is never called here)
	srv, err := newServer(webConfig{dataDir: dir, auditDir: dir, baseURL: ts.URL, instance: "http://127.0.0.1:1", clientID: "id",
		clientSecret: "sec", secret: []byte(strings.Repeat("s", 32)), roles: []string{"Sábios"}, lang: "pt"})
	if err != nil {
		t.Fatal(err)
	}
	if d := api.CheckSpec(openapiDoc, srv.apiRoutes(http.NewServeMux()).Routes()); len(d) > 0 {
		t.Fatalf("openapi.yaml and the routes differ:\n%s", strings.Join(d, "\n"))
	}
	if code, v := apiGet(t, ts, ts.URL+"/api/v1/openapi.json", ""); code != 200 || v["openapi"] != "3.1.0" {
		t.Fatalf("openapi.json: %d", code)
	}
	for _, p := range []string{"/api/v1/items", "/api/v1/updates", "/api/v1/monitors", "/api/v1/runs", "/api/v1/health", "/api/v1/nothing"} {
		if code, v := apiGet(t, ts, ts.URL+p, ""); code != 401 || v["error"] != "unauthorized" {
			t.Errorf("%s without a token: %d %v", p, code, v)
		}
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/items", "atualiza_0000000000000000_bad"); code != 401 {
		t.Errorf("bad token: %d", code)
	}
}

func TestAPIReads(t *testing.T) {
	ts, _, dir := webServer(t, "Sábios")
	tk, _ := apiTokens(dir, "")
	tok, _, err := tk.Create("cve-watch", "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	code, v := apiGet(t, ts, ts.URL+"/api/v1/items", tok)
	if code != 200 || v["total"] != 5.0 || v["round_at"] == nil || v["version"] == nil {
		t.Fatalf("items: %d %v", code, v)
	}
	_, v = apiGet(t, ts, ts.URL+"/api/v1/items?status=behind&level=major&source=k8s", tok)
	items := v["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["image"] != "n8nio/n8n" || items[0].(map[string]any)["new"] != true {
		t.Fatalf("filtered: %v", v)
	}
	if _, v = apiGet(t, ts, ts.URL+"/api/v1/items?where=zulu/video&limit=1", tok); v["total"] != 2.0 || len(v["items"].([]any)) != 1 {
		t.Fatalf("where + limit: %v", v)
	}
	if _, v = apiGet(t, ts, ts.URL+"/api/v1/items?actionable=1", tok); v["total"] != 4.0 {
		t.Fatalf("actionable: %v", v)
	}
	code, v = apiGet(t, ts, ts.URL+"/api/v1/updates", tok)
	if code != 200 || v["images"] != 5.0 || len(v["updates"].([]any)) != 4 || len(v["notes"].([]any)) != 1 {
		t.Fatalf("updates: %d %v", code, v)
	}
	if code, v = apiGet(t, ts, ts.URL+"/api/v1/monitors", tok); code != 200 || v["monitors"] == nil {
		t.Fatalf("monitors: %d %v", code, v)
	}
	if code, v = apiGet(t, ts, ts.URL+"/api/v1/runs?limit=5", tok); code != 200 || v["runs"] == nil {
		t.Fatalf("runs: %d %v", code, v)
	}
	// no worker in the test: the health says so without failing
	code, v = apiGet(t, ts, ts.URL+"/api/v1/health", tok)
	if code != 200 || v["status"] != "degraded" || v["app"] != "atualiza" {
		t.Fatalf("health: %d %v", code, v)
	}
	for _, bad := range []string{"?status=nope", "?level=huge", "?source=ftp", "?limit=0", "?actionable=yes", "?where=" + strings.Repeat("a", 201)} {
		if code, v := apiGet(t, ts, ts.URL+"/api/v1/items"+bad, tok); code != 400 || v["error"] != "bad_parameter" {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, _ := apiGet(t, ts, ts.URL+"/api/v1/runs?offset=5", tok); code != 400 {
		t.Errorf("runs offset: %d", code)
	}
}
