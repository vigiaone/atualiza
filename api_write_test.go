package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// apiDo sends a request with a body to the API and reads the JSON answer (nil on 204).
func apiDo(t *testing.T, ts interface{ Client() *http.Client }, method, url, token, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, nil
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s %s: not JSON (%d): %s", method, url, resp.StatusCode, b)
	}
	return resp.StatusCode, v
}

func monitorOf(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	m, ok := v["monitor"].(map[string]any)
	if !ok {
		t.Fatalf("no monitor in %v", v)
	}
	return m
}

// The write API (decision 0004): monitors behind monitors:write, run now behind runs:write,
// the page's checks, the file's entries locked, JSON addresses whole only for writers.
func TestAPIWrites(t *testing.T) {
	ts, _, dir := webServer(t, "Sábios")
	tk, _ := apiTokens(dir, "")
	mk := func(name string, scopes ...string) string {
		v, _, err := tk.CreateScoped(name, "test", 0, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	reader, writer, runner := mk("reader"), mk("writer", "read", "monitors:write"), mk("runner", "runs:write")
	st, err := openStore(dbPath(dir), false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seen := filesSeen{Path: "/conf/atualiza.yaml", SeenAt: time.Now().UTC(), Error: "rules[3] (x): unknown kind",
		Rules: []string{"ghcr.io/techarohq/anubis github TecharoHQ/anubis"},
		Watch: []string{"gitlab json:https://gitlab.example.org/api/v4/version?private_token=SECRET#version gitlab https://git.example.org|gitlab-org/gitlab"}}
	if err := st.putJSON(st.db, "files_seen", seen); err != nil {
		t.Fatal(err)
	}
	base := ts.URL + "/api/v1"
	img := `{"type":"image","pattern":"ghcr.io/acme/app","kind":"github","target":"https://github.com/acme/app"}`

	// who may write
	if code, _ := apiDo(t, ts, "POST", base+"/monitors", "", img); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, v := apiDo(t, ts, "POST", base+"/monitors", reader, img); code != 403 || v["error"] != "forbidden" {
		t.Fatalf("read token: %d %v", code, v)
	}
	if code, _ := apiDo(t, ts, "POST", base+"/monitors", runner, img); code != 403 {
		t.Fatalf("runs token on monitors: %d", code)
	}

	// create, read back
	code, v := apiDo(t, ts, "POST", base+"/monitors", writer, img)
	if code != 201 {
		t.Fatalf("create: %d %v", code, v)
	}
	m := monitorOf(t, v)
	id := m["id"].(string)
	if m["target"] != "acme/app" || m["author"] != "token:writer" || m["paused"] != false {
		t.Fatalf("created: %v", m)
	}
	if code, v = apiGet(t, ts, base+"/monitors/"+id, reader); code != 200 || monitorOf(t, v)["pattern"] != "ghcr.io/acme/app" {
		t.Fatalf("get: %d %v", code, v)
	}
	if code, _ = apiGet(t, ts, base+"/monitors/nope", reader); code != 404 {
		t.Fatalf("get unknown: %d", code)
	}

	// conflicts: the same pattern in another case, the file's pattern, the file's project
	for body, want := range map[string]string{
		`{"type":"image","pattern":"GHCR.io/acme/APP","kind":"hub","target":"acme/app"}`:                     "name_taken",
		`{"type":"image","pattern":"ghcr.io/techarohq/anubis","kind":"github","target":"x/y"}`:               "managed_by_file",
		`{"type":"project","name":"GitLab","current":"18.0.0","kind":"github","target":"gitlab-org/gitlab"}`: "managed_by_file",
	} {
		if code, v := apiDo(t, ts, "POST", base+"/monitors", writer, body); code != 409 || v["error"] != want {
			t.Errorf("%s: %d %v, want %s", body, code, v, want)
		}
	}

	// bodies: not one known object (400), not a valid monitor (422)
	for _, body := range []string{``, `null`, `[]`, `"x"`, img + ` {}`, `{"type":"image","oops":1}`} {
		if code, v := apiDo(t, ts, "POST", base+"/monitors", writer, body); code != 400 || v["error"] != "bad_parameter" {
			t.Errorf("body %q: %d %v", body, code, v)
		}
	}
	for _, body := range []string{
		`{"type":"image","pattern":"a b","kind":"github","target":"o/r"}`,
		`{"type":"image","pattern":"x/y","kind":"custom"}`,
		`{"type":"image","pattern":"x/y","kind":"gitea","target":"http://git.example.org|o/r"}`,
		`{"type":"image","pattern":"x/y","kind":"gitea","target":"https://127.0.0.1|o/r"}`,
		`{"type":"project","name":"p","current":"json:https://localhost/v#x","kind":"github","target":"o/r"}`,
		`{"type":"nope","kind":"github"}`,
		// a no-break space (or \v, \f, U+0085) would split the line into other fields
		`{"type":"image","pattern":"nginx\u00a0custom"}`,
		`{"type":"image","pattern":"p\u00a0gitea","kind":"http://127.0.0.1:8080|o/r"}`,
		`{"type":"project","name":"n\u00a01.0","current":"gitea","kind":"http://169.254.169.254|o/r"}`,
		`{"type":"image","pattern":"ghcr.io/techarohq/anubis\u000bgithub","kind":"TecharoHQ/anubis"}`,
		`{"type":"image","pattern":"x/y\u0085hub","kind":"o/r"}`,
		`{"type":"image","pattern":"x/y","kind":"github","target":"o/r\u00a0extra"}`,
	} {
		if code, v := apiDo(t, ts, "POST", base+"/monitors", writer, body); code != 422 || v["error"] != "invalid" {
			t.Errorf("invalid %s: %d %v", body, code, v)
		}
	}

	// a JSON version address with a token: whole for the writer, the host for a reader
	proj := `{"type":"project","name":"app","current":"json:https://api.example.org/v?key=TOKEN1#version","kind":"github","target":"acme/app","note":"n"}`
	code, v = apiDo(t, ts, "POST", base+"/monitors", writer, proj)
	if code != 201 {
		t.Fatalf("project: %d %v", code, v)
	}
	pid := monitorOf(t, v)["id"].(string)
	_, v = apiGet(t, ts, base+"/monitors/"+pid, reader)
	short := monitorOf(t, v)["current"].(string)
	if strings.Contains(short, "TOKEN1") || short != "json:https://api.example.org/…#version" {
		t.Fatalf("reader sees %q", short)
	}
	_, v = apiGet(t, ts, base+"/monitors", reader)
	if b, _ := json.Marshal(v); strings.Contains(string(b), "TOKEN1") {
		t.Fatalf("list shows the token to a reader: %s", b)
	}
	if _, v = apiGet(t, ts, base+"/monitors/"+pid, writer); !strings.Contains(monitorOf(t, v)["current"].(string), "TOKEN1") {
		t.Fatalf("writer sees %v", v)
	}
	// what a reader got, written back (paused now): the stored address stays
	put := `{"type":"project","name":"app","current":"` + short + `","kind":"github","target":"acme/app","paused":true}`
	code, v = apiDo(t, ts, "PUT", base+"/monitors/"+pid, writer, put)
	if code != 200 || monitorOf(t, v)["paused"] != true || !strings.Contains(monitorOf(t, v)["current"].(string), "TOKEN1") ||
		monitorOf(t, v)["author"] != "token:writer" || monitorOf(t, v)["note"] != nil { // PUT replaces: no note now
		t.Fatalf("put: %d %v", code, v)
	}

	// PUT: the type is the monitor's; names stay unique; unknown ids
	if code, v := apiDo(t, ts, "PUT", base+"/monitors/"+pid, writer, img); code != 422 {
		t.Errorf("type change: %d %v", code, v)
	}
	if code, v := apiDo(t, ts, "PUT", base+"/monitors/"+id, writer, `{"type":"image","pattern":"ghcr.io/techarohq/ANUBIS","kind":"github","target":"o/r"}`); code != 409 || v["error"] != "managed_by_file" {
		t.Errorf("put onto the file: %d %v", code, v)
	}
	if code, _ := apiDo(t, ts, "PUT", base+"/monitors/nope", writer, img); code != 404 {
		t.Errorf("put unknown: %d", code)
	}
	if code, v := apiDo(t, ts, "PUT", base+"/monitors/"+id, writer, `{"type":"image","pattern":"ghcr.io/acme/app","kind":"hub","target":"acme/app"}`); code != 200 || monitorOf(t, v)["kind"] != "hub" {
		t.Errorf("put same name: %d %v", code, v)
	}

	// the round treats them as web monitors (anonymous lookups); the paused one is left out
	ms, _ := st.Monitors()
	files := &Files{}
	rules, watches := roundLists(files, true, ms)
	if len(rules) != 1 || !rules[0].Web || rules[0].Pattern != "ghcr.io/acme/app" || len(watches) != 0 {
		t.Fatalf("round lists: %+v %+v", rules, watches)
	}

	// delete
	if code, _ := apiDo(t, ts, "DELETE", base+"/monitors/"+id, reader, ""); code != 403 {
		t.Errorf("delete with a read token: %d", code)
	}
	if code, _ := apiDo(t, ts, "DELETE", base+"/monitors/"+id, writer, ""); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if code, _ := apiDo(t, ts, "DELETE", base+"/monitors/"+id, writer, ""); code != 404 {
		t.Errorf("delete again: %d", code)
	}

	// run now
	if code, _ := apiDo(t, ts, "POST", base+"/runs", writer, `{"kind":"round"}`); code != 403 {
		t.Errorf("run with a monitors token: %d", code)
	}
	if code, v := apiDo(t, ts, "POST", base+"/runs", runner, `{"kind":"round"}`); code != 202 || v["queued"] != true {
		t.Errorf("run: %d %v", code, v)
	}
	if code, v := apiDo(t, ts, "POST", base+"/runs", runner, `{"kind":"round"}`); code != 409 || v["error"] != "already_queued" {
		t.Errorf("run twice: %d %v", code, v)
	}
	if code, _ := apiDo(t, ts, "POST", base+"/runs", runner, `{"kind":"report"}`); code != 202 {
		t.Errorf("report: %d", code)
	}
	if code, v := apiDo(t, ts, "POST", base+"/runs", runner, `{"kind":"rm"}`); code != 422 {
		t.Errorf("bad kind: %d %v", code, v)
	}
	js, _ := st.Jobs(10)
	if len(js) != 2 || js[0].CreatedBy != "token:runner" {
		t.Fatalf("jobs: %+v", js)
	}

	// config: the refusal's text and the addresses whole only for the writer
	code, v = apiGet(t, ts, base+"/config", reader)
	c, _ := v["config"].(map[string]any)
	if b, _ := json.Marshal(v); code != 200 || c["refused"] != true || c["error"] != nil || strings.Contains(string(b), "SECRET") {
		t.Fatalf("config for a reader: %d %s", code, b)
	}
	_, v = apiGet(t, ts, base+"/config", writer)
	c, _ = v["config"].(map[string]any)
	if b, _ := json.Marshal(v); c["error"] == nil || !strings.Contains(string(b), "SECRET") {
		t.Fatalf("config for the writer: %s", b)
	}

	// the audit log names the token and never the address's secret
	b, err := os.ReadFile(filepath.Join(dir, "access.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(b)
	for _, want := range []string{`"event":"api-write"`, `"event":"monitor-add","page":"` + pid, `"account":"token:writer"`, `"event":"monitor-remove"`, `"event":"run-round"`} {
		if !strings.Contains(log, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	if strings.Contains(log, "TOKEN1") {
		t.Errorf("audit holds the address's token:\n%s", log)
	}
}

// A browser session never writes, even an admin's: the API has no CSRF token.
func TestAPIWritesRefuseSessions(t *testing.T) {
	ts, _, _ := monitorsServerWith(t, false)
	ad := signedIn(t, ts, "ad")
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/monitors", strings.NewReader(`{"type":"image","pattern":"x/y","kind":"github","target":"o/r"}`))
	resp, err := ad.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("session write: %d", resp.StatusCode)
	}
}

// The page and the API share the rule: a pattern the file has, or one a web monitor has.
func TestPageMonitorConflicts(t *testing.T) {
	file := &Files{Rules: []Rule{{Pattern: "nginx", Kind: "hub"}}, Watches: []Watch{{Name: "gitlab"}}}
	ms := []Monitor{{ID: "a", Type: "image", Pattern: "ghcr.io/x/y"}, {ID: "b", Type: "project", Name: "app"}}
	for _, c := range []struct {
		m    Monitor
		want error
	}{
		{Monitor{ID: "n", Type: "image", Pattern: "NGINX"}, errFileTaken},
		{Monitor{ID: "n", Type: "project", Name: "GitLab"}, errFileTaken},
		{Monitor{ID: "n", Type: "image", Pattern: "ghcr.io/X/y"}, errDuplicate},
		{Monitor{ID: "n", Type: "project", Name: "App"}, errDuplicate},
		{Monitor{ID: "a", Type: "image", Pattern: "ghcr.io/x/y"}, nil}, // itself
		{Monitor{ID: "n", Type: "project", Name: "ghcr.io/x/y"}, nil},  // other type
		{Monitor{ID: "n", Type: "image", Pattern: "other"}, nil},
	} {
		if got := conflict(ms, c.m, file); got != c.want {
			t.Errorf("%+v: %v, want %v", c.m, got, c.want)
		}
	}
}
