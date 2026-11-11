package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gitlab.gutocarvalho.net/open/gcn/goweb/creds"
	"gitlab.gutocarvalho.net/open/gcn/goweb/jobs"
	"gitlab.gutocarvalho.net/open/gcn/goweb/notify"
	"gitlab.gutocarvalho.net/open/gcn/goweb/sqlitekit"
)

// The database (ATUALIZA_DB, default <data>/atualiza.db): web monitors, what was announced
// (State), the last round (Report), and goweb's worker tables: schedule and job queue
// (jobs), sealed credentials (creds), notification channels and deliveries (notify). The
// worker writes the rounds; the page writes monitors and settings. WAL lets both use the
// file at once. The upstream tag cache stays a file (upstream.json): it is only a cache.

const storeSchema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS monitors (
  id TEXT PRIMARY KEY,
  position INTEGER NOT NULL,
  data TEXT NOT NULL          -- the Monitor as JSON
);
`

type (
	JobStore     = jobs.Store
	CredStore    = creds.Store
	ChannelStore = notify.Store
)

// Store is the database.
type Store struct {
	db *sql.DB
	mu sync.Mutex // UpdateMonitors: one change at a time
	*JobStore
	*CredStore
	*ChannelStore
}

func dbPath(dataDir string) string { return env("ATUALIZA_DB", filepath.Join(dataDir, "atualiza.db")) }

// openStore opens the database; read-write creates it and its tables.
func openStore(path string, readOnly bool) (*Store, error) {
	db, err := sqlitekit.Open(path, readOnly, storeSchema, jobs.Schema, creds.Schema, notify.Schema)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, JobStore: &jobs.Store{DB: db}, CredStore: &creds.Store{DB: db}, ChannelStore: &notify.Store{DB: db}}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) getJSON(key string, v any) (bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

func (s *Store) putJSON(q interface {
	Exec(string, ...any) (sql.Result, error)
}, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b))
	return err
}

// Meta reads a small value the worker reports to the page ("" when unset).
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta writes one.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// State is what was announced (empty before the first round).
func (s *Store) State() (*State, error) {
	st := &State{Notified: map[string]string{}}
	if _, err := s.getJSON("state", st); err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}
	if st.Notified == nil {
		st.Notified = map[string]string{}
	}
	return st, nil
}

// SaveState keeps what was announced.
func (s *Store) SaveState(st *State) error { return s.putJSON(s.db, "state", st) }

// Report is the last round; ok is false before the first.
func (s *Store) Report() (*Report, bool, error) {
	var r Report
	ok, err := s.getJSON("report", &r)
	if err != nil {
		return nil, false, fmt.Errorf("report: %w", err)
	}
	return &r, ok, nil
}

// SaveReport keeps the last round.
func (s *Store) SaveReport(r Report) error { return s.putJSON(s.db, "report", r) }

// LastRound is when the last round ran (zero = never): the worker's "already covered".
func (s *Store) LastRound() (time.Time, error) {
	r, ok, err := s.Report()
	if err != nil || !ok {
		return time.Time{}, err
	}
	return r.At, nil
}

// Monitors are the web monitors, in the order they were added.
func (s *Store) Monitors() ([]Monitor, error) {
	rows, err := s.db.Query(`SELECT data FROM monitors ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Monitor
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var m Monitor
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpdateMonitors reads, changes and writes the web monitors in one transaction.
func (s *Store) UpdateMonitors(change func([]Monitor) ([]Monitor, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ms, err := s.Monitors()
	if err != nil {
		return err
	}
	if ms, err = change(ms); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM monitors`); err != nil {
		return err
	}
	for i, m := range ms {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO monitors (id, position, data) VALUES (?, ?, ?)`, m.ID, i, string(b)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// importFiles brings the 0.4 files into the database, once: state.json and report.json
// from the data directory, the web monitors from monitorsFile. It returns what it did
// ("" when it had been done already). The files are left where they are.
func (s *Store) importFiles(dataDir, monitorsFile string) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// the mark first: it takes the write lock, so the page and the worker can't both import
	res, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('imported', ?) ON CONFLICT(key) DO NOTHING`, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	did := "imported:"
	if b, err := readIfExists(filepath.Join(dataDir, "state.json")); err != nil {
		return "", err
	} else if b != nil {
		st := &State{}
		if err := json.Unmarshal(b, st); err != nil {
			return "", fmt.Errorf("state.json: %w", err)
		}
		if err := s.putJSON(tx, "state", st); err != nil {
			return "", err
		}
		did += fmt.Sprintf(" state (%d announced)", len(st.Notified))
	}
	if b, err := readIfExists(filepath.Join(dataDir, "report.json")); err != nil {
		return "", err
	} else if b != nil {
		var r Report
		if err := json.Unmarshal(b, &r); err != nil {
			return "", fmt.Errorf("report.json: %w", err)
		}
		if err := s.putJSON(tx, "report", r); err != nil {
			return "", err
		}
		did += fmt.Sprintf(" report (%d images, %s)", len(r.Items), r.At.UTC().Format(time.RFC3339))
	}
	if monitorsFile != "" {
		ms, err := loadMonitors(monitorsFile)
		if err != nil {
			return "", err
		}
		for i, m := range ms {
			b, _ := json.Marshal(m)
			if _, err := tx.Exec(`INSERT INTO monitors (id, position, data) VALUES (?, ?, ?) ON CONFLICT(id) DO NOTHING`, m.ID, i, string(b)); err != nil {
				return "", err
			}
		}
		did += fmt.Sprintf(" %d web monitor(s)", len(ms))
	}
	if did == "imported:" {
		did = "new database: no 0.4 files to import"
	}
	return did, tx.Commit()
}

func readIfExists(path string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 -- data dir from the operator's configuration
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// storeFor opens the database for a round. A dry run never writes: it opens the file
// read-only, or, before the first real round, a database in memory filled from the files.
func storeFor(c *config, dry bool) (*Store, error) {
	path := dbPath(c.dataDir)
	if dry {
		if _, err := os.Stat(path); err == nil {
			return openStore(path, true)
		}
		st, err := openStore(":memory:", false)
		if err != nil {
			return nil, err
		}
		if _, err := st.importFiles(c.dataDir, c.monitorsFile); err != nil {
			st.Close()
			return nil, err
		}
		return st, nil
	}
	if err := os.MkdirAll(c.dataDir, 0o750); err != nil {
		return nil, err
	}
	st, err := openStore(path, false)
	if err != nil {
		return nil, err
	}
	if did, err := st.importFiles(c.dataDir, c.monitorsFile); err != nil {
		st.Close()
		return nil, err
	} else if did != "" {
		log.Printf("%s", did)
	}
	return st, nil
}
