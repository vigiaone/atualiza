package main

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

// Reporting to a central platform (vigia.one; goweb/report, decision 0005): after each round
// the worker queues the round as the panel shows it (report.AtualizaRound, one key, each round
// replacing the one before) and sends it. Settings by environment, as every other setting:
// ATUALIZA_VIGIA_CENTRAL_URL and ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV (the name of the variable
// with the token, VIGIA_CENTRAL_*). Queueing never blocks a round: an error is logged.

// centralSettings reads the two variables (zero: reporting off).
func centralSettings(getenv func(string) string) report.Settings {
	return report.Settings{URL: strings.TrimSpace(getenv("ATUALIZA_VIGIA_CENTRAL_URL")),
		TokenEnv: strings.TrimSpace(getenv("ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV"))}
}

const centralWhere = "ATUALIZA_VIGIA_CENTRAL"

// panelUpdates is the panel's "to update" table: the actionable images grouped, marked new
// when announced since the last report, siblings folded; with the counts of the tiles (before
// folding). The page and the platform both use it.
func panelUpdates(rep *Report, st *State) (ups []Update, behind, fresh, major int) {
	since := st.since(st.LastReportAt)
	for _, u := range group(rep.Items) {
		u.New = since[u.Image+":"+u.Tag]
		if u.New {
			fresh++
		}
		if u.Level == "major" {
			major++
		}
		ups = append(ups, u)
	}
	return collapse(ups), len(ups), fresh, major
}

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

// queueRound puts the round in the platform's queue, when reporting is on. Never fails the
// round: the messages already went out and the state is saved.
func (s *Store) queueRound(ctx context.Context, rep *Report, st *State) {
	if !s.reporting {
		return
	}
	data, err := json.Marshal(centralRound(rep, st))
	if err == nil {
		err = s.rep.Enqueue(ctx, s.db.DB, report.Item{Kind: report.KindAtualizaRound, Key: report.AtualizaRoundKey, At: rep.At, Data: data})
	}
	if err != nil {
		log.Printf("vigia central: round not queued: %v", err)
		return
	}
	if s.kick != nil {
		s.kick()
	}
}

// newReporter is the worker's sender, nil when reporting is off. The token is read here, the
// only place that uses it.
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
	r := &report.Reporter{Store: st.rep, URL: c.URL, Token: token, Component: "atualiza",
		AppVersion: version, Instance: name, Log: func(m string) { log.Print(m) }}
	st.reporting, st.kick = true, r.Kick
	return r, nil
}

// reportNow is `atualiza report`: queue the last round for the platform now (the worker sends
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
	st.reporting = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	data, _ := json.Marshal(centralRound(rep, state))
	if err := st.rep.Enqueue(ctx, st.db.DB, report.Item{Kind: report.KindAtualizaRound, Key: report.AtualizaRoundKey, At: rep.At, Data: data}); err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	fmt.Fprintln(out, "queued the last round; the worker sends it")
	return 0
}
