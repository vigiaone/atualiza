// atualiza: finds the software we run that has a newer stable release upstream,
// and tells the people who update it, by direct message on Mastodon.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/logkit"
	_ "time/tzdata" // the image has no zone files
)

type config struct {
	sources    map[string]bool
	infra      bool
	infraAPI   bool // infrastructure images checked for the API alone
	rulesFile  string
	dataDir    string
	lang       string
	loc        *time.Location
	reportDay  int // -1: every day; 0-6: that weekday
	reportHour int
	noReport   bool
	cacheTTL   time.Duration
	pushURL    string
	ghToken    string
	hubLogin   string            // "user:token", saved on the page
	hostTokens map[string]string // gitlab@<host>, forgejo@<host>, saved on the page

	k8sGitLab, k8sProject, k8sRef, k8sPath, k8sToken string
	// k8sPublicOnly: the Git source's GitLab host was set on the page (Settings → Sources)
	// and is not the environment's, so the archive is fetched through publicClient: an admin
	// can't point the worker at an internal address. The operator's ATUALIZA_K8S_GITLAB is
	// trusted, like everything else set in the file or the environment.
	k8sPublicOnly bool

	sshKey, sshKnownHosts string

	monitorsFile string // monitors added on the web page (optional)

	// configFile is atualiza.yaml (ATUALIZA_CONFIG): the lists and the settings. loaded is its
	// lists as the worker last accepted them; getenv the file's view (config_settings.go), for
	// the optional parts' settings (report.go).
	configFile string
	loaded     *Files
	getenv     func(string) string

	mastoURL, mastoToken, notifyTo string

	maxChars  int
	reportURL string
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

// loadConfig is the command line's: atualiza.yaml read once (no last good copy, as a dry run
// shows what the file says now), where the process runs and its secrets from the environment.
func loadConfig() (*config, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	l, err := readFile(path)
	if err != nil {
		return nil, err
	}
	return l.worker(os.Getenv)
}

// loadConfigFrom builds the worker's config from get, the file's view (config_settings.go):
// every ATUALIZA_* name here is a key of atualiza.yaml, a fixed secret or where the process
// runs. Errors never quote a value.
func loadConfigFrom(get func(string) string) (*config, error) {
	e := func(k, def string) string {
		if v := get(k); v != "" {
			return v
		}
		return def
	}
	c := &config{
		sources:       map[string]bool{},
		infra:         e("ATUALIZA_INFRA", "no") == "yes",
		infraAPI:      e("ATUALIZA_INFRA_API", "no") == "yes",
		dataDir:       e("ATUALIZA_DATA", "/data"),
		lang:          e("ATUALIZA_LANG", "en"),
		pushURL:       e("ATUALIZA_PUSH_URL", ""),
		ghToken:       e("ATUALIZA_GITHUB_TOKEN", ""),
		k8sGitLab:     e("ATUALIZA_K8S_GITLAB", ""),
		k8sProject:    e("ATUALIZA_K8S_PROJECT", ""),
		k8sRef:        e("ATUALIZA_K8S_REF", "main"),
		k8sPath:       e("ATUALIZA_K8S_PATH", "apps"),
		k8sToken:      e("ATUALIZA_K8S_TOKEN", ""),
		sshKey:        e("ATUALIZA_SSH_KEY", ""),
		sshKnownHosts: e("ATUALIZA_SSH_KNOWN_HOSTS", ""),
		monitorsFile:  e("ATUALIZA_MONITORS", ""),
		mastoURL:      e("ATUALIZA_MASTODON_URL", ""),
		mastoToken:    e("ATUALIZA_MASTODON_TOKEN", ""),
		notifyTo:      e("ATUALIZA_NOTIFY_TO", ""),
		reportURL:     e("ATUALIZA_REPORT_URL", ""),
		getenv:        get,
	}
	mc, err := strconv.Atoi(e("ATUALIZA_MAX_CHARS", "1200"))
	if err != nil || mc < 200 {
		return nil, fmt.Errorf("ATUALIZA_MAX_CHARS: a number of characters, at least 200")
	}
	c.maxChars = mc
	for _, s := range strings.Fields(e("ATUALIZA_SOURCES", "")) {
		if s != "k8s" && s != "ssh" && s != "watch" {
			return nil, fmt.Errorf("ATUALIZA_SOURCES: each source is k8s, ssh or watch")
		}
		c.sources[s] = true
	}
	if len(c.sources) == 0 {
		return nil, fmt.Errorf("ATUALIZA_SOURCES is empty: set k8s, ssh and/or watch")
	}
	if c.sources["k8s"] && (c.k8sGitLab == "" || c.k8sProject == "") {
		return nil, fmt.Errorf("source k8s needs ATUALIZA_K8S_GITLAB and ATUALIZA_K8S_PROJECT")
	}
	if c.sources["ssh"] && (c.sshKey == "" || c.sshKnownHosts == "") {
		return nil, fmt.Errorf("source ssh needs ATUALIZA_SSH_KEY and ATUALIZA_SSH_KNOWN_HOSTS")
	}
	if c.loc, err = time.LoadLocation(e("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return nil, fmt.Errorf("ATUALIZA_TIMEZONE: not a known time zone (Area/City, or UTC)")
	}
	if err := c.parseReport(e("ATUALIZA_REPORT", "daily 9")); err != nil {
		return nil, err
	}
	if c.cacheTTL, err = time.ParseDuration(e("ATUALIZA_UPSTREAM_TTL", "6h")); err != nil || c.cacheTTL < 0 {
		return nil, fmt.Errorf("ATUALIZA_UPSTREAM_TTL: a duration like 6h (0 = no cache)")
	}
	if _, ok := texts[c.lang]; !ok {
		return nil, fmt.Errorf("ATUALIZA_LANG: en or pt")
	}
	return c, nil
}

// parseReport: "daily 9", "monday 9" or "off".
func (c *config) parseReport(v string) error {
	f := strings.Fields(strings.ToLower(v))
	if len(f) == 1 && (f[0] == "off" || f[0] == "no") {
		c.noReport = true
		return nil
	}
	bad := fmt.Errorf("ATUALIZA_REPORT: daily HOUR, WEEKDAY HOUR or off")
	if len(f) != 2 {
		return bad
	}
	h, err := strconv.Atoi(f[1])
	if err != nil || h < 0 || h > 23 {
		return bad
	}
	c.reportHour, c.reportDay = h, -1
	if f[0] == "daily" {
		return nil
	}
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if strings.ToLower(wd.String()) == f[0] {
			c.reportDay = int(wd)
			return nil
		}
	}
	return bad
}

// upstreamBases lets tests point the upstream APIs at a fake server.
var upstreamBases func(*Upstream)

// Report is the result of one round, kept as data/report.json.
type Report struct {
	At      time.Time `json:"at"`
	Version string    `json:"version"`
	Items   []Item    `json:"items"`
	Notes   []string  `json:"notes,omitempty"`
}

// userCLI manages the panel's local accounts (panel.sign_in.type local, or a local provider in
// the providers file): atualiza user add ana editor. It reads the panel's own sign-in config
// from atualiza.yaml (authConfig over the file's panel view, read once), so it manages the
// accounts the panel signs in with (the provider's id, users_file and totp_level); run it with
// the panel's environment. Deleting, disabling or demoting an account also revokes the API
// tokens it made on the web, and a new account under an old name starts with none (goweb 0015).
func userCLI(args []string, stdin io.Reader, stdout io.Writer) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	l, err := readFile(path)
	if err != nil {
		return err
	}
	view := l.set.view("panel", os.Getenv)
	dir := env("ATUALIZA_AUDIT_DIR", env("ATUALIZA_DATA", "/data"))
	// Managing accounts uses neither the public address nor the cookie secret: the CLI does
	// not need them set (a random secret never equals ATUALIZA_AUTH_KEY).
	filler := make([]byte, 32)
	if _, err := rand.Read(filler); err != nil {
		return err
	}
	getenv := func(k string) string {
		v := view(k)
		if strings.TrimSpace(v) != "" {
			return v
		}
		switch k {
		case "ATUALIZA_BASE_URL":
			return "https://cli.invalid"
		case "ATUALIZA_SECRET":
			return hex.EncodeToString(filler)
		}
		return v
	}
	ac, err := authConfig(getenv, dir)
	if err != nil {
		return fmt.Errorf("the panel's sign-in settings: %w", fileError(err, "panel", l.set))
	}
	lp, ok := localProvider(ac)
	if !ok {
		return errors.New("no local provider in the panel's sign-in (panel.sign_in.type local, or a local provider in the providers file): accounts are managed at the provider")
	}
	if lp.Tokens, err = apiTokens(dir, view("ATUALIZA_TRUSTED_PROXIES")); err != nil {
		return err
	}
	closeAuth, err := signInDB(env(authDBEnv, ""), &ac, lp.Tokens)
	if err != nil {
		return err
	}
	defer closeAuth()
	return lp.CLI().Run(args, stdin, stdout)
}

// tokenCLI: the API's tokens: atualiza token add <name> [--days N] [--scope S]... | list |
// revoke <id>. add prints the token once: pipe it straight into the vault. (The failure limit's
// proxies only matter to the panel's HTTP requests.)
func tokenCLI(args []string, stdout io.Writer) error {
	t, err := apiTokens(env("ATUALIZA_AUDIT_DIR", env("ATUALIZA_DATA", "/data")), "")
	if err != nil {
		return err
	}
	closeAuth, err := signInDB(env(authDBEnv, ""), &auth.Config{}, t)
	if err != nil {
		return err
	}
	defer closeAuth()
	return auth.RunTokenCLI(t, args, stdout)
}

// commands are the optional parts' subcommands, registered from their own file's init
// (report.go's report-all): the usage line after "atualiza ", and what runs it (exit code).
var commands = map[string]command{}

type command struct {
	usage string
	run   func(args []string, out, errw io.Writer) int
}

func main() {
	dry := flag.Bool("dry-run", false, "print the messages instead of sending them; keep the state as it is")
	forceSummary := flag.Bool("report", false, "send the report now, whatever the time")
	table := flag.Bool("table", false, "print every image (not only the ones behind)")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: atualiza [-dry-run] [-report] [-table]\n       atualiza serve\n       atualiza worker [-once]\n")
		for _, name := range slices.Sorted(maps.Keys(commands)) {
			fmt.Fprintf(os.Stderr, "       atualiza %s\n", commands[name].usage)
		}
		fmt.Fprintf(os.Stderr, "       atualiza user list|add|passwd|level|disable|enable|totp-reset ...\n       atualiza token add <name> [--days N] [--scope S]...|list|revoke <id>\n       atualiza db import <atualiza.db>   (into ATUALIZA_DB=postgres://...)\n       atualiza config import [-rules F] [-watch F] [-targets F] > atualiza.yaml | config check <file>\n\nOne round: list what runs, compare with upstream, message what is new.\nSettings in atualiza.yaml (ATUALIZA_CONFIG; see README), secrets in the environment.\n\n")
		flag.PrintDefaults()
	}
	healthcheck := flag.Bool("healthcheck", false, "serve mode: exit 0 if the page answers (for the container)")
	if len(os.Args) > 1 && os.Args[1] == "user" {
		if err := userCLI(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "token" {
		if err := tokenCLI(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(configCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "db" {
		os.Exit(dbCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 {
		if cmd, ok := commands[os.Args[1]]; ok {
			os.Exit(cmd.run(os.Args[2:], os.Stdout, os.Stderr))
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		logkit.Init("atualiza-worker", version) // one JSON object per line (goweb 0018)
		os.Exit(runWorker(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		flag.Parse()
		if *healthcheck {
			os.Exit(probeHealth(env("ATUALIZA_LISTEN", ":8080")))
		}
		logkit.Init("atualiza", version)
		if err := serve(); err != nil {
			logkit.Fatal(err)
		}
		return
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("atualiza", version)
		return
	}
	log.SetFlags(0)
	c, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	st, err := storeFor(c, *dry)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	if _, err := run(ctx, c, st, roundOpts{dry: *dry, forceReport: *forceSummary, table: *table, print: true, autoReport: true}); err != nil {
		push(c, "down", err.Error())
		log.Fatal(err)
	}
}

// healthURL is where the container healthcheck finds the page. It follows ATUALIZA_LISTEN:
// a wildcard or empty host means "this machine".
func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// probeHealth is `atualiza serve -healthcheck`: 0 when the page answers within 3 seconds.
func probeHealth(listen string) int {
	u, err := healthURL(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ATUALIZA_LISTEN:", err)
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(u) // #nosec G107 -- local health probe, URL built from our own listen address
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// roundOpts: how a round runs.
type roundOpts struct {
	dry         bool // print the messages; write nothing
	forceReport bool // send the report now
	table       bool // print every image
	print       bool // print the table (the command line)
	// deliver sends the round's message through the channels set on the page; nil = the
	// Mastodon account of worker.mastodon, as before 0.6.
	deliver func(ctx context.Context, out outgoing) error
	// autoReport: the first round at or after the report hour sends the report (the
	// command line, run from cron). The worker queues the report as a job of its own.
	autoReport bool
	// mute: alerts held (maintenance): news are neither sent nor marked, so they go out
	// after; a report asked for still goes.
	mute bool
}

func run(ctx context.Context, c *config, store *Store, o roundOpts) (string, error) {
	dry, forceSummary, table := o.dry, o.forceReport, o.table
	hc := &http.Client{Timeout: 60 * time.Second}
	ua := "atualiza/" + version
	files, err := c.files()
	if err != nil {
		return "", err
	}
	webMonitors, err := store.Monitors()
	if err != nil {
		return "", fmt.Errorf("monitors: %w", err)
	}
	rules, allWatches := roundLists(files, c.sources["watch"], webMonitors)
	var fileWatches []Watch
	if c.sources["watch"] {
		fileWatches = files.Watches
	}
	webWatches := allWatches[len(fileWatches):]
	st, err := store.State()
	if err != nil {
		return "", err
	}

	// 1. what runs
	var items []Item
	var notes []string
	failed := 0
	if c.sources["k8s"] {
		token := c.k8sToken
		if t := c.hostTokens["gitlab@"+hostOf(c.k8sGitLab)]; t != "" {
			token = t // saved on the page for that host
		}
		k8sHTTP := hc
		if c.k8sPublicOnly {
			k8sHTTP = publicClient(60 * time.Second)
		}
		k := &K8sRepo{HTTP: k8sHTTP, GitLab: c.k8sGitLab, Project: c.k8sProject, Ref: c.k8sRef, Path: c.k8sPath, Token: token, UA: ua}
		it, err := k.Items(ctx)
		if err != nil {
			log.Printf("k8s: %v", err) // the whole error only here: the note is read by every signed-in user
			notes = append(notes, "k8s: "+k8sNote(err))
			failed++
		}
		items = append(items, it...)
	}
	if c.sources["ssh"] {
		targets, skips := files.Targets, files.Skips
		cfg, err := newSSHConfig(c.sshKey, c.sshKnownHosts)
		if err != nil {
			return "", err
		}
		p := &SSHProbe{Targets: targets, Config: cfg, Timeout: 5 * time.Minute, Parallel: 6}
		it, n := p.Items(ctx)
		if len(it) == 0 && len(targets) > 0 {
			failed++
		}
		if len(skips) > 0 {
			// CI job containers and the like: gone before classification, report, state and messages
			var skipped map[string]int
			it, skipped = applySkips(it, skips)
			log.Printf("ssh: %s", skipSummary(skipped))
		}
		items, notes = append(items, it...), append(notes, n...)
	}
	if c.sources["watch"] {
		it, n := watchItems(ctx, fileWatches, hc, ua)
		if len(it) == 0 && len(fileWatches) > 0 {
			failed++
		}
		items, notes = append(items, it...), append(notes, n...)
	}
	if len(webWatches) > 0 {
		// added on the web: their version URLs only reach public addresses
		it, n := webWatchItems(ctx, webWatches, ua)
		items, notes = append(items, it...), append(notes, n...)
	}
	if failed == len(c.sources) {
		return "", fmt.Errorf("no source answered: %s", strings.Join(notes, "; "))
	}
	kept := items[:0]
	for _, it := range items {
		it.Quiet = it.Infra && !c.infra
		if (it.Quiet && !c.infraAPI) || (it.watch == nil && where(rules, it.Image).Kind == "ignore") {
			continue
		}
		kept = append(kept, it)
	}
	items = kept

	// 2. upstream, once per image:tag
	// public addresses only: web monitors choose Forgejo/GitLab base URLs
	up := &Upstream{HTTP: publicClient(60 * time.Second), GitHubToken: c.ghToken, HubLogin: c.hubLogin, HostTokens: c.hostTokens,
		UserAgent: ua, Hub: "https://hub.docker.com", GitHub: "https://api.github.com"}
	if upstreamBases != nil {
		up.HTTP = hc // tests: fake upstreams on 127.0.0.1
		upstreamBases(up)
	}
	cachePath := filepath.Join(c.dataDir, "upstream.json")
	if c.cacheTTL > 0 {
		up.TTL = c.cacheTTL
		up.Cached = loadCache(cachePath)
	}
	checkAll(ctx, up, rules, items)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Source != items[j].Source {
			return items[i].Source < items[j].Source
		}
		return items[i].Where < items[j].Where
	})

	now := time.Now().In(c.loc)
	if err := os.MkdirAll(c.dataDir, 0o750); err != nil {
		return "", err
	}
	rep := Report{At: now, Version: version, Items: items, Notes: notes}
	if !dry {
		if err := store.SaveReport(rep); err != nil {
			return "", err
		}
		// a copy for pages before 0.5 (atualiza.bolha.io), until they are retired
		if err := writeJSON(filepath.Join(c.dataDir, "report.json"), rep); err != nil {
			log.Print("report.json: ", err)
		}
	}
	if o.print {
		printTable(items, table)
	}
	for _, n := range notes {
		log.Print("note: ", n)
	}

	// 3. what to say
	t := tr(c.lang)
	ups := group(items)
	news := st.news(ups)
	summary := forceSummary || (o.autoReport && st.reportDue(now, c.reportDay, c.reportHour, c.noReport))
	held := map[string]bool{}
	if o.mute && !summary && len(news) > 0 {
		log.Printf("alerts held: %d new version(s) not sent", len(news))
		for _, u := range news {
			held[u.Image+":"+u.Tag] = true
		}
		news = nil // not sent, not marked: they go out when the hold ends
	}
	var out *outgoing
	if summary {
		// everything behind; the ones announced since the last report (or now) marked new
		fresh := st.since(st.LastReportAt)
		for _, u := range news {
			fresh[u.Image+":"+u.Tag] = true
		}
		marked := make([]Update, len(ups))
		for i, u := range ups {
			u.New = fresh[u.Image+":"+u.Tag]
			marked[i] = u
		}
		h := fmt.Sprintf(t["report"], len(fresh), len(ups))
		if len(ups) == 0 {
			h = t["report_ok"]
		}
		var footer []string
		if len(notes) > 0 {
			footer = append(footer, fmt.Sprintf(t["unreach"], strings.Join(notes, "; ")))
		}
		out = &outgoing{What: "report", Header: h, List: marked, Footer: footer, N: len(fresh)}
	} else if len(news) > 0 {
		h := t["news_one"]
		if len(news) > 1 {
			h = fmt.Sprintf(t["news_many"], len(news))
		}
		out = &outgoing{What: "news", Header: h, List: news, N: len(news)}
	}
	summaryLine := fmt.Sprintf("%d images, %d behind, %d new", len(told(items)), len(ups), len(news))
	if summary {
		summaryLine += ", report sent"
	}
	if len(held) > 0 {
		summaryLine += fmt.Sprintf(", %d held", len(held))
	}
	if len(notes) > 0 {
		summaryLine += "\nnotes: " + strings.Join(notes, "; ")
	}
	log.Printf("%s", strings.SplitN(summaryLine, "\n", 2)[0])

	if out != nil {
		switch {
		case dry:
			// what the environment's Mastodon account would post
			m := &Mastodon{HTTP: hc, Base: c.mastoURL, Token: c.mastoToken, UA: ua}
			for _, p := range compose(*out, mentionsOf(c.notifyTo), legacyLimit(ctx, c, m), c.reportURL, t) {
				fmt.Println("----- message -----")
				fmt.Println(p)
			}
		case o.deliver != nil:
			if err := o.deliver(ctx, *out); err != nil {
				return "", err
			}
		default:
			if err := sendLegacy(ctx, c, hc, ua, *out, t); err != nil {
				return "", err
			}
		}
	}
	if dry {
		return summaryLine, nil
	}
	// announced (in the news or in the report): don't repeat until upstream moves again
	st.log(news, now)
	var announced []Update
	for _, u := range ups {
		if !held[u.Image+":"+u.Tag] {
			announced = append(announced, u)
		}
	}
	st.mark(announced)
	st.prune(items, now)
	if summary {
		st.LastReport, st.LastReportAt = now.Format("2006-01-02"), now
	}
	if c.cacheTTL > 0 {
		for k, v := range up.Cached { // upstreams no image uses any more
			if now.Sub(v.At) > 7*24*time.Hour {
				delete(up.Cached, k)
			}
		}
		if err := writeJSON(cachePath, up.Cached); err != nil {
			log.Print("upstream cache: ", err)
		}
	}
	if err := store.SaveState(st); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(c.dataDir, "state.json"), st); err != nil { // the copy for pages before 0.5
		log.Print("state.json: ", err)
	}
	for _, f := range store.afterRound { // after the state: the platform sees what the panel shows
		f(ctx, &rep, st)
	}
	push(c, "up", fmt.Sprintf("%d images, %d behind", len(told(items)), len(ups)))
	return summaryLine, nil
}

func printTable(items []Item, all bool) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "WHERE\tIMAGE\tCURRENT\tLATEST\tSTATUS\tLEVEL\tDATA")
	for _, it := range items {
		if !all && !actionable(it.Verdict.Status) && it.Verdict.Status != StUnknown {
			continue
		}
		where := it.Where
		if it.Container != "" {
			where += " (" + it.Container + ")"
		}
		lv := it.Verdict.Level
		if it.Verdict.Pin != "" {
			lv += " pin=" + it.Verdict.Pin
		}
		fmt.Fprintf(w, "%s:%s\t%s\t%s\t%s\t%s\t%s\t%s\n", it.Source, where, shortImage(it.Image), it.Tag,
			it.Verdict.Latest, it.Verdict.Status, lv, it.Data)
	}
	w.Flush()
}

// push: Uptime Kuma push monitor, when configured. Best effort.
func push(c *config, status, msg string) {
	if c.pushURL == "" {
		return
	}
	u, err := url.Parse(c.pushURL)
	if err != nil {
		return
	}
	q := u.Query()
	q.Set("status", status)
	q.Set("msg", msg)
	u.RawQuery = q.Encode()
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Get(u.String())
	if err == nil {
		resp.Body.Close()
	}
}

// dbCommand: atualiza db import <file.db> copies a SQLite database into the PostgreSQL one named
// by ATUALIZA_DB, once, into a fresh database (the file is only read).
func dbCommand(args []string, out, errw io.Writer) int {
	if len(args) != 2 || args[0] != "import" {
		fmt.Fprintln(errw, "usage: atualiza db import <atualiza.db>   (target: ATUALIZA_DB=postgres://...)")
		return 2
	}
	target := os.Getenv("ATUALIZA_DB")
	if !isDSN(target) {
		fmt.Fprintln(errw, "ATUALIZA_DB must be the PostgreSQL DSN to import into")
		return 2
	}
	if _, err := os.Stat(args[1]); err != nil { // #nosec G703 -- the operator's own argument on the command line
		fmt.Fprintf(errw, "%s: no such file\n", args[1])
		return 2
	}
	st, err := openStore(target, false)
	if err != nil {
		fmt.Fprintln(errw, err)
		return 1
	}
	defer st.Close()
	if err := st.ImportSQLite(args[1], out); err != nil {
		fmt.Fprintln(errw, "import:", err)
		return 1
	}
	fmt.Fprintln(out, "import done")
	return 0
}

// checkAll looks up each image:tag once (eight at a time) and gives every item its verdict.
func checkAll(ctx context.Context, up *Upstream, rules []Rule, items []Item) {
	verdicts := map[string]Verdict{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, it := range items {
		k := key(it)
		mu.Lock()
		_, seen := verdicts[k]
		if !seen {
			// a placeholder, set once: setting it again for a later item with the same
			// image and tag would wipe a verdict whose lookup already finished
			verdicts[k] = Verdict{}
		}
		mu.Unlock()
		if seen {
			continue
		}
		wg.Add(1)
		go func(it Item, k string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var v Verdict
			if it.watch != nil {
				v = up.checkWatch(ctx, *it.watch, it.Tag)
			} else {
				v = up.Check(ctx, rules, it.Image, it.Tag)
			}
			mu.Lock()
			verdicts[k] = v
			mu.Unlock()
		}(it, k)
	}
	wg.Wait()
	for i := range items {
		items[i].Verdict = verdicts[key(items[i])]
	}
}
