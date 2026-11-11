package main

import (
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- TOTP is defined over HMAC-SHA1
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Everyone signed in sees the schedule; administrators change it, editors queue a round
// or the report now, viewers do neither.
func TestSchedulePage(t *testing.T) {
	ts, dir, _ := monitorsServer(t)
	vi, ed, ad := signedIn(t, ts, "vi"), signedIn(t, ts, "ed"), signedIn(t, ts, "ad")
	if code, body := get(t, vi, ts.URL+"/settings"); code != 200 || !strings.Contains(body, "Only administrators change the schedule") ||
		!strings.Contains(body, "The worker has not started yet") || strings.Contains(body, "Run a round now") {
		t.Fatalf("viewer: %d\n%s", code, body)
	}
	good := url.Values{"every": {"3"}, "minute": {"5"}, "report": {"1"}, "report_hour": {"8"}, "tz": {"UTC"}, "mute": {"2h"}}
	if code, _ := post(t, ed, ts.URL+"/settings/save", good); code != 403 {
		t.Fatalf("editor saved the schedule: %d", code)
	}
	if code, _ := post(t, vi, ts.URL+"/settings/run", url.Values{"kind": {"round"}}); code != 403 {
		t.Fatalf("viewer queued a round: %d", code)
	}
	bad := url.Values{"every": {"2"}, "minute": {"5"}, "report_hour": {"8"}, "tz": {"UTC"}, "mute": {"none"}}
	if code, _ := post(t, ad, ts.URL+"/settings/save", bad); code != 422 {
		t.Fatalf("bad schedule: %d", code)
	}
	if code, body := post(t, ad, ts.URL+"/settings/save", good); code != 200 || !strings.Contains(body, "Schedule saved") || !strings.Contains(body, "Alerts held until") {
		t.Fatalf("admin save: %d\n%s", code, body)
	}
	if code, body := post(t, ed, ts.URL+"/settings/run", url.Values{"kind": {"report"}}); code != 200 || !strings.Contains(body, "Queued") {
		t.Fatalf("editor run: %d", code)
	}
	if _, body := post(t, ed, ts.URL+"/settings/run", url.Values{"kind": {"report"}}); !strings.Contains(body, "already queued") {
		t.Fatal("the same manual job twice")
	}
	st, err := openStore(filepath.Join(dir, "atualiza.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sc, ok, _ := st.Schedule()
	if !ok || sc.EveryHours != 3 || sc.Minute != 5 || sc.DailyHour != 8 || sc.MuteUntil.IsZero() {
		t.Fatalf("stored: %+v", sc)
	}
	js, _ := st.Jobs(5)
	if len(js) != 1 || js[0].Kind != "report" || js[0].CreatedBy != "ed" {
		t.Fatalf("jobs: %+v", js)
	}
}

// totp is RFC 6238 (HMAC-SHA1, 30 s, 6 digits), as an authenticator app computes it.
func totp(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	o := sum[len(sum)-1] & 0x0f
	n := (binary.BigEndian.Uint32(sum[o:o+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", n)
}
