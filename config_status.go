package main

import (
	"log"
	"strconv"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/confkit"
)

// filesSeen is the operator's lists as the worker last read them, published in the database
// each tick (like sources_seen): the page lists them and offers their credentials without
// reading or mounting any file.
type filesSeen struct {
	Path         string     `json:"path,omitempty"` // ATUALIZA_CONFIG; empty with the three text files
	Digest       string     `json:"digest,omitempty"`
	LoadedAt     *time.Time `json:"loaded_at,omitempty"`
	FromLastGood bool       `json:"from_last_good,omitempty"`
	Error        string     `json:"error,omitempty"` // the last refusal of the file
	ErrorAt      *time.Time `json:"error_at,omitempty"`
	Rules        []string   `json:"rules"`
	Watch        []string   `json:"watch"`
	Targets      int        `json:"targets"`
	Skips        int        `json:"skips"`
	SeenAt       time.Time  `json:"seen_at"`
}

// FilesSeen reads what the worker published (ok false before its first tick).
func (s *Store) FilesSeen() (filesSeen, bool, error) {
	var f filesSeen
	ok, err := s.getJSON("files_seen", &f)
	return f, ok, err
}

// LastGood keeps the last config file the worker accepted, so a restart on a broken file starts
// on that copy instead of failing.
func (s *Store) LastGood() confkit.LastGood { return confkit.DBLastGood{DB: s.db.DB} }

// reload reads atualiza.yaml again when it changed. A refused file keeps the lists in force
// (logged once per refusal).
func (w *worker) reload() {
	if w.conf == nil {
		return
	}
	_, before := w.conf.Current()
	changed, err := w.conf.Check()
	if err != nil {
		if before.Err == nil || before.Err.Error() != err.Error() {
			log.Printf("config %s refused, keeping the one in force: %v", before.Path, err)
		}
		return
	}
	if !changed {
		return
	}
	next, _ := w.conf.Current()
	w.cfg.loaded = next
	log.Printf("config %s reloaded: %s", before.Path, next.summary())
}

func (f *Files) summary() string {
	return strings.Join([]string{
		plural(len(f.Rules), "rule"), plural(len(f.Watches), "watch entry"), plural(len(f.Targets), "target"), plural(len(f.Skips), "skip"),
	}, ", ")
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	if strings.HasSuffix(what, "entry") {
		return strconv.Itoa(n) + " " + strings.TrimSuffix(what, "y") + "ies"
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// publishFiles tells the page what the lists hold and how the file stands.
func (w *worker) publishFiles() {
	seen := filesSeen{SeenAt: w.now().UTC(), Rules: []string{}, Watch: []string{}}
	f, err := w.cfg.files()
	if err != nil {
		seen.Error = err.Error()
	} else {
		seen.Rules, seen.Watch, seen.Targets, seen.Skips = f.RuleLines, f.WatchLines, len(f.Targets), len(f.Skips)
		if seen.Rules == nil {
			seen.Rules = []string{}
		}
		if seen.Watch == nil {
			seen.Watch = []string{}
		}
	}
	if w.conf != nil {
		_, st := w.conf.Current()
		seen.Path, seen.Digest, seen.FromLastGood = st.Path, st.Digest, st.FromLastGood
		if !st.LoadedAt.IsZero() {
			t := st.LoadedAt.UTC()
			seen.LoadedAt = &t
		}
		if st.Err != nil {
			seen.Error = st.Err.Error()
			t := st.ErrAt.UTC()
			seen.ErrorAt = &t
		}
	}
	if err := w.st.putJSON(w.st.db, "files_seen", seen); err != nil {
		log.Printf("config status: %v", err)
	}
}

// fileLists: the operator's lists for the page. When the page has the text files itself
// (ATUALIZA_RULES / ATUALIZA_WATCH) it reads them, as before; otherwise it takes what the
// worker published.
func (s *server) fileLists() *Files {
	if s.cfg.rulesFile != "" || s.cfg.watchFile != "" {
		out := &Files{}
		if f, err := loadTextFiles(s.cfg.rulesFile, "", ""); err != nil {
			log.Printf("files: %v", err)
		} else {
			out.Rules, out.RuleLines = f.Rules, f.RuleLines
		}
		if f, err := loadTextFiles("", s.cfg.watchFile, ""); err != nil {
			log.Printf("files: %v", err)
		} else {
			out.Watches, out.WatchLines = f.Watches, f.WatchLines
		}
		return out
	}
	seen, ok, err := s.st.FilesSeen()
	if err != nil || !ok {
		if err != nil {
			log.Printf("files: %v", err)
		}
		return &Files{}
	}
	f := &Files{RuleLines: seen.Rules, WatchLines: seen.Watch}
	// the worker checked them; a line that doesn't parse here (an older or newer worker) is
	// still listed, only its credentials are not offered
	f.Rules, _ = parseRules(strings.NewReader(strings.Join(seen.Rules, "\n")))
	f.Watches, _ = parseWatch(strings.NewReader(strings.Join(seen.Watch, "\n")))
	return f
}
