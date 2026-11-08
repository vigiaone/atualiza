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
	// LastSummary: date (YYYY-MM-DD, local) of the last full summary.
	LastSummary string `json:"last_summary,omitempty"`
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
	Where  []string
}

// group the actionable items by image:tag, sorted major first.
func group(items []Item) []Update {
	by := map[string]*Update{}
	for _, it := range items {
		if !actionable(it.Verdict.Status) {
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
	}
	out := make([]Update, 0, len(by))
	for _, u := range by {
		sort.Strings(u.Where)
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

// forget entries for images no longer running, so the file doesn't grow forever.
func (s *State) prune(items []Item) {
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

// summaryDue: is today the summary weekday, and no summary sent today yet?
func (s *State) summaryDue(now time.Time, day time.Weekday, off bool) bool {
	return !off && now.Weekday() == day && s.LastSummary != now.Format("2006-01-02")
}

func shortImage(img string) string {
	for _, p := range []string{"docker.io/library/", "docker.io/", "library/"} {
		img = strings.TrimPrefix(img, p)
	}
	return img
}
