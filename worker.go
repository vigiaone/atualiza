package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/confkit"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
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
	cfg  *config
	conf *confkit.Reloader[*loadedFile] // atualiza.yaml, read again each tick (nil in some tests)
	// started is the file's settings the worker was built from: a reload that changes them
	// says they wait for a restart
	started fileSettings
	st      *Store
	key     *seal.Key // opens what the page sealed; nil = nothing can be saved there
	now     func() time.Time
	// credClient checks credentials (tests point it at fakes); nil = public addresses only
	credClient *http.Client
}

// workerStarts are the optional parts' starts, registered from their own file's init
// (report.go), run before the first tick; once is `worker -once`. What one returns runs after
// that single tick (nil: nothing). A start never stops the worker: it logs its own errors.
var workerStarts []func(ctx context.Context, w *worker, once bool) func(context.Context)

func runWorker(args []string) int {
	fs := flag.NewFlagSet("atualiza worker", flag.ContinueOnError)
	once := fs.Bool("once", false, "one tick and exit (tests, debugging)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if env(authDBEnv, "") != "" { // the worker talks to the outside: it must not be able to write an account
		fmt.Fprintf(log.Writer(), "%s is the panel's: remove it from the worker's environment\n", authDBEnv)
		return 2
	}
	path, err := configPath()
	if err != nil {
		fmt.Fprintln(log.Writer(), err)
		return 2
	}
	// the database first: the file's last good copy lives there
	st, err := openWorkerStore(env("ATUALIZA_DATA", "/data"))
	if err != nil {
		fmt.Fprintln(log.Writer(), err)
		return 1
	}
	defer st.Close()
	w := &worker{st: st, now: time.Now}
	if err := w.openConfig(path); err != nil {
		fmt.Fprintln(log.Writer(), err)
		return 2
	}
	c := w.cfg
	if err := st.importOnce(c); err != nil {
		fmt.Fprintln(log.Writer(), err)
		return 1
	}
	if c.reportDay >= 0 {
		log.Printf("worker.report names a weekday: the worker's report is daily (change it on the Schedule page)")
	}
	if k := os.Getenv("ATUALIZA_WORKER_KEY"); k != "" {
		if w.key, err = seal.ParsePrivate(k); err != nil {
			fmt.Fprintln(log.Writer(), "ATUALIZA_WORKER_KEY:", err)
			return 2
		}
	} else {
		log.Printf("ATUALIZA_WORKER_KEY is not set: credentials and channels cannot be saved on the page")
	}
	ctx := context.Background()
	var afterOnce []func(context.Context)
	for _, start := range workerStarts {
		if f := start(ctx, w, *once); f != nil {
			afterOnce = append(afterOnce, f)
		}
	}
	if *once {
		code := w.tick(ctx)
		for _, f := range afterOnce {
			f(ctx)
		}
		return code
	}
	log.Printf("atualiza %s worker started", version)
	w.runner().Run(context.Background())
	return 0
}

// openConfig loads atualiza.yaml for the worker, which reads it again each tick, and builds
// w.cfg from it. The last good copy is kept in the database: a restart on a broken file starts
// on it.
func (w *worker) openConfig(path string) error {
	conf, err := confkit.NewReloader(path, confkit.Options{LastGood: w.st.LastGood()}, func(b []byte) (*loadedFile, error) {
		l, err := parseFile(path, b)
		if err != nil {
			return nil, err
		}
		_, err = l.worker(os.Getenv)
		return l, err
	})
	if err != nil {
		return fmt.Errorf("ATUALIZA_CONFIG %s: %v", path, err)
	}
	l, status := conf.Current()
	c, err := l.worker(os.Getenv)
	if err != nil { // the reloader accepted it a moment ago: only a racing environment gets here
		return err
	}
	w.conf, w.cfg, w.started = conf, c, l.set
	startLog(path, status, l.set, "worker")
	return nil
}

// defaultSchedule is the cron's: a round every hour at :47, the report at worker.report's
// hour, in timezone. Written on the first tick; afterwards the page changes it.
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
		BeforeTick: func(time.Time) {
			w.reload()
			w.publishFiles()
			if w.key != nil {
				if err := w.st.SetMeta("worker_pubkey", w.key.PublicHex()); err != nil {
					log.Printf("worker key: %v", err)
				}
			}
			w.withCredentials(w.services()) // report what is in use, for the page
			w.publishSources()
		},
		Handlers: map[string]jobs.Handler{
			"round":  w.round(false),
			"report": w.round(true),
			"test_credential": func(ctx context.Context, j *jobs.Job, _ jobs.Schedule) (string, bool) {
				return w.testCredential(ctx, j.Payload)
			},
			"test_channel": func(ctx context.Context, j *jobs.Job, _ jobs.Schedule) (string, bool) {
				return w.testChannel(ctx, j.Payload, j.CreatedBy)
			},
			"import_channels": func(ctx context.Context, j *jobs.Job, _ jobs.Schedule) (string, bool) {
				return w.importChannels(ctx, j.CreatedBy)
			},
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
		c := withPageSources(w.withCredentials(w.services()), w.st)
		o := roundOpts{forceReport: report, mute: sc.Muted(w.now())}
		what := "news"
		if report {
			what = "report"
		}
		held := ""
		if chans, web := w.channels(what); web {
			if report && len(chans) == 0 {
				// running it would mark the news as told; the next round tells them instead
				return "no channel is set to receive the report: not sent", true
			}
			o.deliver = w.deliver(chans)
			if !report && len(chans) == 0 {
				// channels exist but none takes the news: hold them instead of marking them
				// told to nobody
				o.mute, held = true, "no channel is set to receive the news: held\n"
			}
		}
		res, err := run(ctx, c, w.st, o)
		if err != nil {
			push(w.cfg, "down", err.Error())
			w.failureNotice(ctx, err)
			return err.Error(), false
		}
		return held + res, true
	}
}

// services: the credentials the page offers for this configuration: github, dockerhub
// and a slot per GitLab/Forgejo host the rules and watch files name.
func (w *worker) services() []string {
	f, err := w.cfg.files()
	if err != nil {
		f = &Files{}
	}
	return servicesFor(f, withPageSources(w.cfg, w.st))
}

// servicesFor: the operator's lists only (web monitors are looked up without host tokens),
// plus the Kubernetes manifests' GitLab.
func servicesFor(f *Files, c *config) []string {
	out := credentialServices(f.Rules, f.Watches)
	if h := hostOf(c.k8sGitLab); c.sources["k8s"] && h != "" && !slices.Contains(out, "gitlab@"+h) {
		out = append(out, "gitlab@"+h) // the Kubernetes manifests' GitLab
	}
	return out
}
