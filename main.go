// atualiza: finds the software we run that has a newer stable release upstream,
// and tells the people who update it, by direct message on Mastodon.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	_ "time/tzdata" // the image has no zone files
)

type config struct {
	sources   map[string]bool
	infra     bool
	rulesFile string
	dataDir   string
	lang      string
	loc       *time.Location
	summary   time.Weekday
	noSummary bool
	pushURL   string
	ghToken   string

	k8sGitLab, k8sProject, k8sRef, k8sPath, k8sToken string

	sshTargets, sshKey, sshKnownHosts string

	watchFile string

	mastoURL, mastoToken, notifyTo string
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func loadConfig() (*config, error) {
	c := &config{
		sources:       map[string]bool{},
		infra:         env("ATUALIZA_INFRA", "no") == "yes",
		rulesFile:     env("ATUALIZA_RULES", ""),
		dataDir:       env("ATUALIZA_DATA", "/data"),
		lang:          env("ATUALIZA_LANG", "en"),
		pushURL:       env("ATUALIZA_PUSH_URL", ""),
		ghToken:       env("ATUALIZA_GITHUB_TOKEN", ""),
		k8sGitLab:     env("ATUALIZA_K8S_GITLAB", ""),
		k8sProject:    env("ATUALIZA_K8S_PROJECT", ""),
		k8sRef:        env("ATUALIZA_K8S_REF", "main"),
		k8sPath:       env("ATUALIZA_K8S_PATH", "apps"),
		k8sToken:      env("ATUALIZA_K8S_TOKEN", ""),
		sshTargets:    env("ATUALIZA_SSH_TARGETS", ""),
		sshKey:        env("ATUALIZA_SSH_KEY", ""),
		sshKnownHosts: env("ATUALIZA_SSH_KNOWN_HOSTS", ""),
		watchFile:     env("ATUALIZA_WATCH", ""),
		mastoURL:      env("ATUALIZA_MASTODON_URL", ""),
		mastoToken:    env("ATUALIZA_MASTODON_TOKEN", ""),
		notifyTo:      env("ATUALIZA_NOTIFY_TO", ""),
	}
	for _, s := range strings.Fields(env("ATUALIZA_SOURCES", "")) {
		if s != "k8s" && s != "ssh" && s != "watch" {
			return nil, fmt.Errorf("ATUALIZA_SOURCES: unknown source %q (k8s, ssh, watch)", s)
		}
		c.sources[s] = true
	}
	if len(c.sources) == 0 {
		return nil, fmt.Errorf("ATUALIZA_SOURCES is empty: set k8s, ssh and/or watch")
	}
	if c.sources["k8s"] && (c.k8sGitLab == "" || c.k8sProject == "") {
		return nil, fmt.Errorf("source k8s needs ATUALIZA_K8S_GITLAB and ATUALIZA_K8S_PROJECT")
	}
	if c.sources["ssh"] && (c.sshTargets == "" || c.sshKey == "" || c.sshKnownHosts == "") {
		return nil, fmt.Errorf("source ssh needs ATUALIZA_SSH_TARGETS, ATUALIZA_SSH_KEY and ATUALIZA_SSH_KNOWN_HOSTS")
	}
	if c.sources["watch"] && c.watchFile == "" {
		return nil, fmt.Errorf("source watch needs ATUALIZA_WATCH")
	}
	var err error
	if c.loc, err = time.LoadLocation(env("ATUALIZA_TIMEZONE", "UTC")); err != nil {
		return nil, fmt.Errorf("ATUALIZA_TIMEZONE: %w", err)
	}
	switch d := strings.ToLower(env("ATUALIZA_SUMMARY_DAY", "monday")); d {
	case "off", "no", "none":
		c.noSummary = true
	default:
		found := false
		for wd := time.Sunday; wd <= time.Saturday; wd++ {
			if strings.ToLower(wd.String()) == d {
				c.summary, found = wd, true
			}
		}
		if !found {
			return nil, fmt.Errorf("ATUALIZA_SUMMARY_DAY: %q is not a weekday or off", d)
		}
	}
	if _, ok := texts[c.lang]; !ok {
		return nil, fmt.Errorf("ATUALIZA_LANG: %q (en, pt)", c.lang)
	}
	return c, nil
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

func main() {
	dry := flag.Bool("dry-run", false, "print the messages instead of sending them; keep the state as it is")
	forceSummary := flag.Bool("summary", false, "send the full summary now, whatever the day")
	table := flag.Bool("table", false, "print every image (not only the ones behind)")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: atualiza [-dry-run] [-summary] [-table]\n\nOne round: list what runs, compare with upstream, message what is new.\nConfiguration by environment (see README).\n\n")
		flag.PrintDefaults()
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
	if err := run(ctx, c, *dry, *forceSummary, *table); err != nil {
		push(c, "down", err.Error())
		log.Fatal(err)
	}
}

func run(ctx context.Context, c *config, dry, forceSummary, table bool) error {
	hc := &http.Client{Timeout: 60 * time.Second}
	ua := "atualiza/" + version
	rules, err := loadRules(c.rulesFile)
	if err != nil {
		return fmt.Errorf("rules: %w", err)
	}
	statePath := filepath.Join(c.dataDir, "state.json")
	st, err := loadState(statePath)
	if err != nil {
		return err
	}

	// 1. what runs
	var items []Item
	var notes []string
	failed := 0
	if c.sources["k8s"] {
		k := &K8sRepo{HTTP: hc, GitLab: c.k8sGitLab, Project: c.k8sProject, Ref: c.k8sRef, Path: c.k8sPath, Token: c.k8sToken, UA: ua}
		it, err := k.Items(ctx)
		if err != nil {
			notes = append(notes, "k8s: "+err.Error())
			failed++
		}
		items = append(items, it...)
	}
	if c.sources["ssh"] {
		f, err := os.Open(c.sshTargets)
		if err != nil {
			return err
		}
		targets, err := parseTargets(f)
		f.Close()
		if err != nil {
			return err
		}
		cfg, err := newSSHConfig(c.sshKey, c.sshKnownHosts)
		if err != nil {
			return err
		}
		p := &SSHProbe{Targets: targets, Config: cfg, Timeout: 5 * time.Minute, Parallel: 6}
		it, n := p.Items(ctx)
		if len(it) == 0 && len(targets) > 0 {
			failed++
		}
		items, notes = append(items, it...), append(notes, n...)
	}
	if c.sources["watch"] {
		f, err := os.Open(c.watchFile)
		if err != nil {
			return err
		}
		ws, err := parseWatch(f)
		f.Close()
		if err != nil {
			return err
		}
		it, n := watchItems(ctx, ws, hc, ua)
		if len(it) == 0 && len(ws) > 0 {
			failed++
		}
		items, notes = append(items, it...), append(notes, n...)
	}
	if failed == len(c.sources) {
		return fmt.Errorf("no source answered: %s", strings.Join(notes, "; "))
	}
	kept := items[:0]
	for _, it := range items {
		if (it.Infra && !c.infra) || (it.watch == nil && where(rules, it.Image).Kind == "ignore") {
			continue
		}
		kept = append(kept, it)
	}
	items = kept

	// 2. upstream, once per image:tag
	up := &Upstream{HTTP: hc, GitHubToken: c.ghToken, UserAgent: ua, Hub: "https://hub.docker.com", GitHub: "https://api.github.com"}
	if upstreamBases != nil {
		upstreamBases(up)
	}
	verdicts := map[string]Verdict{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, it := range items {
		k := key(it)
		mu.Lock()
		_, seen := verdicts[k]
		verdicts[k] = Verdict{}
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
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Source != items[j].Source {
			return items[i].Source < items[j].Source
		}
		return items[i].Where < items[j].Where
	})

	now := time.Now().In(c.loc)
	if err := os.MkdirAll(c.dataDir, 0o750); err != nil {
		return err
	}
	if !dry {
		if err := writeJSON(filepath.Join(c.dataDir, "report.json"), Report{At: now, Version: version, Items: items, Notes: notes}); err != nil {
			return err
		}
	}
	printTable(items, table)
	for _, n := range notes {
		log.Print("note: ", n)
	}

	// 3. what to say
	t := tr(c.lang)
	ups := group(items)
	news := st.news(ups)
	summary := forceSummary || st.summaryDue(now, c.summary, c.noSummary)
	mentions := mentionsOf(c.notifyTo)
	var parts []string
	m := &Mastodon{HTTP: hc, Base: c.mastoURL, Token: c.mastoToken, UA: ua}
	limit := 500
	if c.mastoURL != "" {
		limit = m.Limit(ctx)
	}
	if summary {
		h := fmt.Sprintf(t["summary"], len(ups))
		if len(ups) == 0 {
			h = t["summary_ok"]
		}
		var footer []string
		if len(notes) > 0 {
			footer = append(footer, fmt.Sprintf(t["unreach"], strings.Join(notes, "; ")))
		}
		parts = messages(h, ups, footer, mentions, limit, t)
	} else if len(news) > 0 {
		h := t["news_one"]
		if len(news) > 1 {
			h = fmt.Sprintf(t["news_many"], len(news))
		}
		parts = messages(h, news, nil, mentions, limit, t)
	}
	log.Printf("%d images, %d behind, %d new, summary=%v", len(items), len(ups), len(news), summary)

	if dry {
		for _, p := range parts {
			fmt.Println("----- message -----")
			fmt.Println(p)
		}
		return nil
	}
	if len(parts) > 0 {
		if c.mastoURL == "" || c.mastoToken == "" || mentions == "" {
			return fmt.Errorf("something to say but ATUALIZA_MASTODON_URL/TOKEN/NOTIFY_TO not set")
		}
		if err := m.Send(ctx, parts); err != nil {
			return err
		}
	}
	// announced (in the news or in the summary): don't repeat until upstream moves again
	st.mark(ups)
	st.prune(items)
	if summary {
		st.LastSummary = now.Format("2006-01-02")
	}
	if err := writeJSON(statePath, st); err != nil {
		return err
	}
	push(c, "up", fmt.Sprintf("%d images, %d behind", len(items), len(ups)))
	return nil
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
