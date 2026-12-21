package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/pgkit/pgtest"
)

// fillStore writes one of everything the store keeps, the way the app writes it.
func fillStore(t *testing.T, s *Store, now time.Time) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SaveState(&State{Notified: map[string]string{"nginx:1.31.11": "1.31.12"}, LastReport: "2026-12-17", LastReportAt: now}))
	must(s.SaveReport(Report{At: now, Version: "0.11.0", Items: []Item{{}}, Notes: []string{"nota"}}))
	must(s.UpdateMonitors(func([]Monitor) ([]Monitor, error) {
		return []Monitor{{ID: "m1", Type: "image", Pattern: "nginx", Kind: "hub", Author: "ana", Created: now},
			{ID: "m2", Type: "project", Name: "kube-vip", Kind: "github", Target: "kube-vip/kube-vip", Current: "v1.2.4", Paused: true, Author: "ana", Created: now}}, nil
	}))
	must(s.SaveSchedule(jobs.Schedule{EveryHours: 1, Minute: 47, Daily: true, DailyHour: 9, TZ: "America/Sao_Paulo"}, "ana", "every 1h", now))
	must(s.Enqueue("round", "round@manual", "ana", now, now))
	must(s.SaveCredential("github", "sealed-text", "ana", now))
	id, err := s.CreateChannel(notify.Channel{Kind: "ntfy", Name: "avisos", Enabled: true, Settings: map[string]string{"topic": "x"},
		Sealed: map[string]string{"token": "sealed"}, Receives: []string{"news"}}, "ana", now)
	must(err)
	must(s.RecordDelivery(notify.Delivery{At: now, ChannelID: id, Channel: "avisos", What: "news", OK: true}))
	must(s.SaveGitSource(GitSource{}))
}

type storeSnap struct {
	State    *State
	Report   *Report
	Monitors []Monitor
	Schedule jobs.Schedule
	Jobs     int
	Creds    map[string]string
	Channels []notify.Channel
	Delivery []notify.Delivery
	Imported string
}

func snapStore(t *testing.T, s *Store) storeSnap {
	t.Helper()
	var x storeSnap
	var err error
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	x.State, err = s.State()
	must(err)
	x.Report, _, err = s.Report()
	must(err)
	x.Monitors, err = s.Monitors()
	must(err)
	x.Schedule, _, err = s.Schedule()
	must(err)
	js, err := s.Jobs(10)
	must(err)
	x.Jobs = len(js)
	x.Creds, err = s.SealedCredentials()
	must(err)
	x.Channels, err = s.Channels()
	must(err)
	x.Delivery, err = s.Deliveries(10)
	must(err)
	x.Imported, err = s.Meta("imported")
	must(err)
	return x
}

// A SQLite database copied into PostgreSQL reads back the same through the store, new ids
// continue after the copied ones, and a second import is refused.
func TestImportSQLiteIntoPostgres(t *testing.T) {
	if os.Getenv(pgtest.BackendEnv) != "postgres" {
		t.Skip("needs GOWEB_TEST_BACKEND=postgres")
	}
	now := time.Now().UTC().Truncate(time.Second)
	path := filepath.Join(t.TempDir(), "old.db")
	src, err := openStore(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.importFiles(t.TempDir(), ""); err != nil { // the "imported" mark, as in production
		t.Fatal(err)
	}
	fillStore(t, src, now)
	want := snapStore(t, src)
	src.Close()
	if len(want.State.Notified) != 1 || len(want.Monitors) != 2 || want.Jobs != 1 || len(want.Creds) != 1 ||
		len(want.Channels) != 1 || len(want.Delivery) != 1 || want.Schedule.Minute != 47 || want.Imported == "" {
		t.Fatalf("the source is not what fillStore wrote: %+v", want)
	}

	dst, err := openStore(pgtest.DSN(t), false)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	var out bytes.Buffer
	if err := dst.ImportSQLite(path, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "monitors") || strings.Contains(out.String(), "skipped") {
		t.Fatalf("report:\n%s", out.String())
	}
	if got := snapStore(t, dst); !reflect.DeepEqual(want, got) {
		t.Fatalf("after import:\nwant %+v\ngot  %+v", want, got)
	}
	id, err := dst.CreateChannel(notify.Channel{Kind: "ntfy", Name: "outro", Settings: map[string]string{"topic": "y"}, Receives: []string{"news"}}, "ana", now)
	if err != nil || id <= want.Channels[0].ID {
		t.Fatalf("new channel id %d after %d: %v", id, want.Channels[0].ID, err)
	}
	if err := dst.ImportSQLite(path, &out); err == nil {
		t.Fatal("import into a database with data must be refused")
	}
}

// atualiza db import: usage, a target that is not PostgreSQL, a missing file.
func TestDBCommandRefusals(t *testing.T) {
	var out, errw bytes.Buffer
	if dbCommand([]string{"import"}, &out, &errw) != 2 {
		t.Fatal("usage not refused")
	}
	t.Setenv("ATUALIZA_DB", filepath.Join(t.TempDir(), "x.db"))
	if dbCommand([]string{"import", "old.db"}, &out, &errw) != 2 || !strings.Contains(errw.String(), "PostgreSQL") {
		t.Fatalf("SQLite target not refused: %s", errw.String())
	}
}
