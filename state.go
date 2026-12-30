package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// State remembers which upstream versions were already announced, so a DM only
// carries news. Kept as JSON in the data directory.
type State struct {
	// Notified: "image:tag" -> the latest upstream already announced for it.
	Notified map[string]string `json:"notified"`
	// LastReport: date (YYYY-MM-DD, local) of the last report; LastReportAt its time.
	LastReport   string    `json:"last_report,omitempty"`
	LastReportAt time.Time `json:"last_report_at,omitempty"`
	// Log: what was announced when, so the report can say what is new since the last one.
	Log []Announced `json:"log,omitempty"`
}

// Announced is one version told in a message.
type Announced struct {
	At     time.Time `json:"at"`
	Key    string    `json:"key"` // image:tag
	Latest string    `json:"latest"`
}

func (s *State) log(news []Update, now time.Time) {
	for _, u := range news {
		s.Log = append(s.Log, Announced{At: now, Key: u.Image + ":" + u.Tag, Latest: u.Latest})
	}
}

// since: keys announced after t.
func (s *State) since(t time.Time) map[string]bool {
	out := map[string]bool{}
	for _, a := range s.Log {
		if a.At.After(t) {
			out[a.Key] = true
		}
	}
	return out
}

func loadState(path string) (*State, error) {
	s := &State{Notified: map[string]string{}}
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- data dir from the operator's configuration
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Notified == nil {
		s.Notified = map[string]string{}
	}
	return s, nil
}

// save atomically (write + rename), so a crash never leaves half a file.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func key(it Item) string { return it.Image + ":" + it.Tag }

// Update: one image line in a message, with every place it runs.
type Update struct {
	Image  string
	Tag    string
	Latest string
	Status string
	Level  string
	Pin    string
	Data   bool
	New    bool     // in the report: announced since the last one
	Group  []string // in a message: sibling images folded into this line (last path element)
	Where  []string
	From   []string // where it was found: k8s, ssh, watch, web, kube (the page shows them)
}

// told: the items people hear about. The quiet ones (worker.infra_api) stay in the saved round
// for /api/v1/items and out of messages, pages, counts and the platform.
func told(items []Item) []Item {
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if !it.Quiet {
			out = append(out, it)
		}
	}
	return out
}

// group the actionable items by image:tag, sorted major first; never the quiet ones.
func group(items []Item) []Update {
	by := map[string]*Update{}
	for _, it := range items {
		if it.Quiet || !actionable(it.Verdict.Status) {
			continue
		}
		k := key(it)
		u, ok := by[k]
		if !ok {
			u = &Update{Image: it.Image, Tag: it.Tag, Latest: it.Verdict.Latest, Status: it.Verdict.Status,
				Level: it.Verdict.Level, Pin: it.Verdict.Pin}
			by[k] = u
		}
		if it.Data != "" {
			u.Data = true
		}
		w := it.Where
		if it.Source == "k8s" {
			w = "k8s:" + it.Where
		}
		if !contains(u.Where, w) {
			u.Where = append(u.Where, w)
		}
		if !contains(u.From, it.Source) {
			u.From = append(u.From, it.Source)
		}
	}
	out := make([]Update, 0, len(by))
	for _, u := range by {
		sort.Strings(u.Where)
		sort.Strings(u.From)
		out = append(out, *u)
	}
	rank := map[string]int{"major": 0, "minor": 1, "patch": 2}
	sort.Slice(out, func(i, j int) bool {
		ri, ok := rank[out[i].Level]
		if !ok {
			ri = 3
		}
		rj, ok := rank[out[j].Level]
		if !ok {
			rj = 3
		}
		if ri != rj {
			return ri < rj
		}
		return out[i].Image < out[j].Image
	})
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// news: the updates whose latest version wasn't announced yet. Marks them.
func (s *State) news(ups []Update) []Update {
	var out []Update
	for _, u := range ups {
		k := u.Image + ":" + u.Tag
		if u.Latest == "" || u.Latest == "?" || s.Notified[k] == u.Latest {
			continue
		}
		out = append(out, u)
	}
	return out
}

func (s *State) mark(ups []Update) {
	for _, u := range ups {
		s.Notified[u.Image+":"+u.Tag] = u.Latest
	}
}

// forget entries for images no longer running, and log lines older than a
// week, so the file doesn't grow forever.
func (s *State) prune(items []Item, now time.Time) {
	kept := s.Log[:0]
	for _, a := range s.Log {
		if now.Sub(a.At) < 7*24*time.Hour {
			kept = append(kept, a)
		}
	}
	s.Log = kept
	live := map[string]bool{}
	for _, it := range items {
		live[key(it)] = true
	}
	for k := range s.Notified {
		if !live[k] {
			delete(s.Notified, k)
		}
	}
}

// reportDue: the first round at or after the report hour, on a report day,
// with no report sent today yet. day -1 = every day.
func (s *State) reportDue(now time.Time, day, hour int, off bool) bool {
	if off || (day >= 0 && int(now.Weekday()) != day) || now.Hour() < hour {
		return false
	}
	return s.LastReport != now.Format("2006-01-02")
}

func shortImage(img string) string {
	for _, p := range []string{"docker.io/library/", "docker.io/", "library/"} {
		img = strings.TrimPrefix(img, p)
	}
	return img
}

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
