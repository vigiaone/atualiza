package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"gitlab.gutocarvalho.net/open/gcn/goweb/jobs"
)

// The worker replaces cron: it reads the schedule from the database (changed on the page),
// queues the rounds and the daily report when they are due, runs the queue ("check now"
// from the page included) and keeps going. It holds the secrets; the page does not.

const (
	workerTick  = 30 * time.Second
	workerLease = time.Hour // a round takes minutes (the SSH probes up to 5); the lease only matters if the worker died
	roundLimit  = 20 * time.Minute
)

type worker struct {
	cfg *config
	st  *Store
	now func() time.Time
}

func runWorker(args []string) int {
	fs := flag.NewFlagSet("atualiza worker", flag.ContinueOnError)
	once := fs.Bool("once", false, "one tick and exit (tests, debugging)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	st, err := storeFor(c, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	if c.reportDay >= 0 {
		log.Printf("ATUALIZA_REPORT names a weekday: the worker's report is daily (change it on the Schedule page)")
	}
	w := &worker{cfg: c, st: st, now: time.Now}
	if *once {
		return w.tick(context.Background())
	}
	log.Printf("atualiza %s worker started", version)
	w.runner().Run(context.Background())
	return 0
}

// defaultSchedule is the cron's: a round every hour at :47, the report at ATUALIZA_REPORT's
// hour, in ATUALIZA_TIMEZONE. Written on the first tick; afterwards the page changes it.
func defaultSchedule(c *config) jobs.Schedule {
	return jobs.Schedule{EveryHours: 1, Minute: 47, Daily: !c.noReport, DailyHour: c.reportHour, TZ: c.loc.String()}
}

func (w *worker) runner() *jobs.Runner {
	return &jobs.Runner{
		Store:    w.st.JobStore,
		Periodic: "round",
		Daily:    "report",
		Default:  defaultSchedule(w.cfg),
		LastRun:  w.st.LastRound,
		Handlers: map[string]jobs.Handler{
			"round":  w.round(false),
			"report": w.round(true),
		},
		Now:   w.now,
		Tick:  workerTick,
		Lease: workerLease,
	}
}

// tick runs one tick: 0 when every job went well.
func (w *worker) tick(ctx context.Context) int {
	if w.runner().TickOnce(ctx) {
		return 0
	}
	return 1
}

// round is a round; report=true sends the report in it.
func (w *worker) round(report bool) jobs.Handler {
	return func(ctx context.Context, _ *jobs.Job, sc jobs.Schedule) (string, bool) {
		ctx, cancel := context.WithTimeout(ctx, roundLimit)
		defer cancel()
		res, err := run(ctx, w.cfg, w.st, roundOpts{forceReport: report, mute: sc.Muted(w.now())})
		if err != nil {
			push(w.cfg, "down", err.Error())
			return err.Error(), false
		}
		return res, true
	}
}
