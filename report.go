package main

// Reporting to a central platform (vigia.one; goweb/report, decision 0005 and its 2026-12-21
// note): after each real round the worker queues the round as the panel shows it
// (report.AtualizaRound, one key, each round replacing the one before) and sends it. Settings
// by environment, as every other setting: ATUALIZA_VIGIA_CENTRAL_URL and
// ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV (the name of the variable with the token, VIGIA_CENTRAL_*).
// Queueing never blocks a round: an error is logged.
//
// Everything about it is in this file. It plugs in through init below (its queue table, its
// start in the worker, `atualiza report-all`); nothing else calls it. An installation that will
// never report removes it: delete this file and report_test.go, and the ATUALIZA_VIGIA_CENTRAL_*
// lines in .env.example and the worker's environment in docker-compose.yml. An existing
// PostgreSQL database keeps the goweb-report migration as applied, harmless (pgkit applies by
// name and ignores names it no longer lists).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"gitlab.gutocarvalho.net/open/base/goweb/report"
)

func init() {
	// the queue table, after the store's own migrations (they only append, decision 0006)
	optionalSQLite = append(optionalSQLite, report.Schema)
	optionalPG = append(optionalPG, report.PostgresMigrations...)
	workerStarts = append(workerStarts, startReporting)
	commands["report-all"] = command{usage: "report-all   (queue the last round for the central platform)",
		run: func(_ []string, out, errw io.Writer) int { return reportNow(out, errw) }}
}

// startReporting is the worker's: with the settings, the rounds are queued and sent (by
// `worker -once` after its tick). A bad setting stops only the reporting: the panel and the
// messages go on; the platform waits for a fixed setting.
func startReporting(ctx context.Context, w *worker, once bool) func(context.Context) {
	rep, err := newReporter(w.st, os.Getenv)
	if err != nil {
		log.Printf("vigia central: %v; not reporting", err)
		return nil
	}
	if rep == nil {
		return nil
	}
	if once {
		return func(ctx context.Context) {
			if _, err := rep.SendOnce(ctx); err != nil {
				log.Printf("vigia central: %v", err)
			}
		}
	}
	go rep.Run(ctx)
	log.Printf("reporting to %s", rep.URL)
	return nil
}

// centralSettings reads the two variables (zero: reporting off).
func centralSettings(getenv func(string) string) report.Settings {
	return report.Settings{URL: strings.TrimSpace(getenv("ATUALIZA_VIGIA_CENTRAL_URL")),
		TokenEnv: strings.TrimSpace(getenv("ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV"))}
}

const centralWhere = "ATUALIZA_VIGIA_CENTRAL"

// The platform's limits (vigia-one checks them again): over them, lines are cut, not refused.
const (
	maxCentralUpdates = 300
	maxCentralWhere   = 30
	maxCentralText    = 200
	maxCentralVersion = 128
)

// centralRound is the round for the platform, fitted to its limits.
func centralRound(rep *Report, st *State) report.AtualizaRound {
	ups, behind, fresh, major := panelUpdates(rep, st)
	r := report.AtualizaRound{At: rep.At, Total: len(rep.Items), Behind: behind, New: fresh, Major: major}
	for _, u := range ups {
		if len(r.Updates) == maxCentralUpdates {
			break
		}
		x := report.AtualizaUpdate{Name: cut(groupName(u), maxCentralText), Image: cut(u.Image, maxCentralText),
			Tag: cut(u.Tag, maxCentralVersion), Latest: cut(u.Latest, maxCentralVersion), Pin: cut(u.Pin, maxCentralVersion),
			Data: u.Data, New: u.New}
		if u.Level == "major" || u.Level == "minor" || u.Level == "patch" {
			x.Level = u.Level
		}
		for _, w := range u.Where {
			if len(x.Where) == maxCentralWhere {
				break
			}
			x.Where = append(x.Where, cut(w, maxCentralText))
		}
		for _, f := range u.From {
			if len(f) <= 16 && f == strings.ToLower(f) && len(x.From) < 8 {
				x.From = append(x.From, f)
			}
		}
		r.Updates = append(r.Updates, x)
	}
	// a JSON object of one item has its limit: drop lines from the end until it fits
	for len(r.Updates) > 0 {
		if b, _ := json.Marshal(r); len(b) <= report.MaxItemData {
			break
		}
		r.Updates = r.Updates[:len(r.Updates)-1]
	}
	return r
}

// cut keeps at most n bytes, on a rune boundary, without control characters.
func cut(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// queueRound puts the round in the platform's queue. Never fails the round: the messages
// already went out and the state is saved.
func queueRound(ctx context.Context, st *Store, q *report.Store, kick func(), rep *Report, state *State) {
	data, err := json.Marshal(centralRound(rep, state))
	if err == nil {
		err = q.Enqueue(ctx, st.db.DB, roundItem(rep, data))
	}
	if err != nil {
		log.Printf("vigia central: round not queued: %v", err)
		return
	}
	if kick != nil {
		kick()
	}
}

func roundItem(rep *Report, data []byte) report.Item {
	return report.Item{Kind: report.KindAtualizaRound, Key: report.AtualizaRoundKey, At: rep.At, Data: data}
}

// newReporter is the worker's sender, nil when reporting is off; it hooks the queueing of each
// round on the store. The token is read here, the only place that uses it.
func newReporter(st *Store, getenv func(string) string) (*report.Reporter, error) {
	c := centralSettings(getenv)
	if !c.Enabled() {
		return nil, c.Check(centralWhere)
	}
	token, err := c.Token(centralWhere, getenv)
	if err != nil {
		return nil, err
	}
	name := getenv("ATUALIZA_INSTANCE_NAME")
	if name == "" {
		name, _ = os.Hostname()
	}
	q := &report.Store{DB: st.db.DB}
	r := &report.Reporter{Store: q, URL: c.URL, Token: token, Component: "atualiza",
		AppVersion: version, Instance: name, Log: func(m string) { log.Print(m) }}
	st.afterRound = append(st.afterRound, func(ctx context.Context, rep *Report, state *State) {
		queueRound(ctx, st, q, r.Kick, rep, state)
	})
	return r, nil
}

// reportNow is `atualiza report-all`: queue the last round for the platform now (the worker sends
// it). For the first time an installation reports, or after the platform lost its data.
func reportNow(out, errw io.Writer) int {
	if !centralSettings(os.Getenv).Enabled() {
		fmt.Fprintln(errw, "report: no central platform set (ATUALIZA_VIGIA_CENTRAL_URL)")
		return 2
	}
	if err := centralSettings(os.Getenv).Check(centralWhere); err != nil {
		fmt.Fprintln(errw, err)
		return 2
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(errw, err)
		return 2
	}
	st, err := storeFor(c, false)
	if err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	defer st.Close()
	rep, ok, err := st.Report()
	if err == nil && !ok {
		err = errNoRound
	}
	var state *State
	if err == nil {
		state, err = st.State()
	}
	if err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	data, _ := json.Marshal(centralRound(rep, state))
	if err := (&report.Store{DB: st.db.DB}).Enqueue(ctx, st.db.DB, roundItem(rep, data)); err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	fmt.Fprintln(out, "queued the last round; the worker sends it")
	return 0
}
