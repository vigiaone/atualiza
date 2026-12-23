package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/confkit"
	"gitlab.gutocarvalho.net/open/base/goweb/creds"
	"gitlab.gutocarvalho.net/open/base/goweb/dbkit"
	"gitlab.gutocarvalho.net/open/base/goweb/jobs"
	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/pgkit"
	"gitlab.gutocarvalho.net/open/base/goweb/sqlitekit"
)

// The database (ATUALIZA_DB: a postgres:// DSN, or a SQLite file, default <data>/atualiza.db):
// web monitors, what was announced (State), the last round (Report), and goweb's worker tables:
// schedule and job queue (jobs), sealed credentials (creds), notification channels and
// deliveries (notify). The worker writes the rounds; the page writes monitors and settings
// (on SQLite, WAL lets both use the file at once). The upstream tag cache stays a file
// (upstream.json): it is only a cache.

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

// pgSchema is storeSchema on PostgreSQL. A released migration is never edited: add atualiza-2.
var pgSchema = []pgkit.Migration{{Name: "atualiza-1", SQL: `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE monitors (
  id TEXT PRIMARY KEY,
  position INTEGER NOT NULL,
  data TEXT NOT NULL
);
`}}

// Optional parts add their tables from their own file's init (report.go), after the store's:
// migrations only append (decision 0006).
var (
	optionalSQLite []string
	optionalPG     []pgkit.Migration
)

// Migrations are every PostgreSQL migration of the store, goweb's tables first: the opposite of
// the go-app-template, kept because it is released (decision 0006). New ones go at the end.
func Migrations() []pgkit.Migration {
	var m []pgkit.Migration
	// confkit's (the last good config file, 0.12) come after atualiza-1: migrations only append
	for _, x := range [][]pgkit.Migration{jobs.PostgresMigrations, creds.PostgresMigrations, notify.PostgresMigrations, pgSchema, confkit.PostgresMigrations, optionalPG} {
		m = append(m, x...)
	}
	return m
}

// isDSN tells a PostgreSQL DSN from a SQLite path.
func isDSN(target string) bool {
	return strings.HasPrefix(target, "postgres://") || strings.HasPrefix(target, "postgresql://")
}

// rdb and rtx rebind each query for the database (? to $n on PostgreSQL), so the SQL here is
// written once.
type rdb struct{ *sql.DB }

func (d rdb) q(query string) string { return dbkit.Rebind(d.DB, query) }
func (d rdb) Exec(query string, args ...any) (sql.Result, error) {
	return d.DB.Exec(d.q(query), args...)
}
func (d rdb) Query(query string, args ...any) (*sql.Rows, error) {
	return d.DB.Query(d.q(query), args...)
}
func (d rdb) QueryRow(query string, args ...any) *sql.Row { return d.DB.QueryRow(d.q(query), args...) }
func (d rdb) Begin() (rtx, error) {
	tx, err := d.DB.Begin()
	return rtx{tx, d}, err
}

type rtx struct {
	*sql.Tx
	d rdb
}

func (t rtx) Exec(query string, args ...any) (sql.Result, error) {
	return t.Tx.Exec(t.d.q(query), args...)
}

// Store is the database.
type Store struct {
	db rdb
	mu sync.Mutex // UpdateMonitors: one change at a time in this process
	*JobStore
	// afterRound runs at the end of a real round, after the state is saved: optional parts
	// add to it when they start in the worker (report.go queues the round for the platform).
	// It never fails the round.
	afterRound []func(context.Context, *Report, *State)
	*CredStore
	*ChannelStore
}

func dbPath(dataDir string) string { return env("ATUALIZA_DB", filepath.Join(dataDir, "atualiza.db")) }

// openStore opens the database (a postgres:// DSN or a SQLite path); read-write creates its
// tables (SQLite) or applies the migrations (PostgreSQL).
func openStore(target string, readOnly bool) (*Store, error) {
	var db *sql.DB
	var err error
	if isDSN(target) {
		db, err = pgkit.Open(target, pgkit.Options{ReadOnly: readOnly}, Migrations()...)
	} else {
		db, err = sqlitekit.Open(target, readOnly, append([]string{storeSchema, jobs.Schema, creds.Schema, notify.Schema, confkit.Schema}, optionalSQLite...)...)
	}
	if err != nil {
		return nil, err
	}
	return &Store{db: rdb{db}, JobStore: &jobs.Store{DB: db}, CredStore: &creds.Store{DB: db}, ChannelStore: &notify.Store{DB: db}}, nil
}

// IsPostgres tells which database the store is on.
func (s *Store) IsPostgres() bool { return dbkit.IsPostgres(s.db.DB) }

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
	raw, err := rawMonitors(s.db)
	if err != nil {
		return nil, err
	}
	return parseMonitors(raw)
}

func rawMonitors(q interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([]string, error) {
	rows, err := q.Query(`SELECT data FROM monitors ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

func parseMonitors(raw []string) ([]Monitor, error) {
	var out []Monitor
	for _, r := range raw {
		var m Monitor
		if err := json.Unmarshal([]byte(r), &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// errMonitorsBusy: other replicas kept changing the monitors under this change.
var errMonitorsBusy = errors.New("the monitors keep changing: try again")

// UpdateMonitors reads, changes and writes the web monitors. When another replica of the panel
// wrote in between, nothing is written and change runs again on the new list: so change may run
// more than once, and may read the store (it runs outside the transaction).
func (s *Store) UpdateMonitors(change func([]Monitor) ([]Monitor, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range 20 {
		raw, err := rawMonitors(s.db)
		if err != nil {
			return err
		}
		ms, err := parseMonitors(raw)
		if err != nil {
			return err
		}
		if ms, err = change(ms); err != nil {
			return err
		}
		if done, err := s.replaceMonitors(raw, ms); done || err != nil {
			return err
		}
	}
	return errMonitorsBusy
}

// replaceMonitors writes ms if the monitors are still the ones read (raw).
func (s *Store) replaceMonitors(raw []string, ms []Monitor) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// a write first: it holds every other writer, in any process, until the commit
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('lock:monitors', '') ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		return false, err
	}
	if now, err := rawMonitors(tx); err != nil || !slices.Equal(now, raw) {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM monitors`); err != nil {
		return false, err
	}
	for i, m := range ms {
		b, err := json.Marshal(m)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO monitors (id, position, data) VALUES (?, ?, ?)`, m.ID, i, string(b)); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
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
		// a dry run reads the real database: on PostgreSQL always (read-only sessions), on
		// SQLite when the file exists
		if isDSN(path) {
			st, err := openStore(path, true)
			if err != nil {
				return nil, err
			}
			// a database not migrated yet (no real round so far) is read like a missing file
			if _, err := st.Meta("imported"); !dbkit.MissingTable(err) {
				if err != nil {
					st.Close()
					return nil, err
				}
				return st, nil
			}
			st.Close()
		} else if _, err := os.Stat(path); err == nil {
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
	st, err := openWorkerStore(c.dataDir)
	if err != nil {
		return nil, err
	}
	if err := st.importOnce(c); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// openWorkerStore opens the database of the data directory (ATUALIZA_DATA, or ATUALIZA_DB) for
// writing. The worker opens it before reading atualiza.yaml: the file's last good copy is there.
func openWorkerStore(dataDir string) (*Store, error) {
	// the data directory holds the cache and the copies for old pages even on PostgreSQL
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, err
	}
	return openStore(dbPath(dataDir), false)
}

// importOnce brings the files of 0.4 in (once, whoever is first: worker or page).
func (s *Store) importOnce(c *config) error {
	did, err := s.importFiles(c.dataDir, c.monitorsFile)
	if err != nil {
		return err
	}
	if did != "" {
		log.Printf("%s", did)
	}
	return nil
}
