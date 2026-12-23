// Package store keeps everything Midwatch knows, in one SQLite file. Agent
// sessions come and go; what a captain or an agent must not forget is here.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver" // registers "sqlite3"
)

//go:embed schema.sql
var schema string

// migrations bring a database from version i to i+1. Released entries never change.
var migrations = []string{schema}

const backupKeep = 3

// ErrNotFound is returned when no row matches.
var ErrNotFound = errors.New("not found")

// NewerError is returned for a database that a newer version has updated. It is
// left as it is.
type NewerError struct{ Has, Knows int }

func (e *NewerError) Error() string {
	return fmt.Sprintf("the database is from a newer Midwatch (version %d, this one knows %d)", e.Has, e.Knows)
}

// BackupError is returned when the copy that comes before an update could not
// be made. The database was not updated.
type BackupError struct {
	Version int
	Err     error
}

func (e *BackupError) Error() string {
	return fmt.Sprintf("backup before migration from version %d: %v", e.Version, e.Err)
}

func (e *BackupError) Unwrap() error { return e.Err }

// Store is the database, and tells its watchers when anything changed.
type Store struct {
	db    *sql.DB
	path  string
	q     querier // the database, or the transaction this store is of
	watch *watch
	types *types
	blobs string
	dirty bool // the transaction changed something
}

type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type watch struct {
	mu      sync.Mutex
	rev     int64
	changed chan struct{}
}

// Open opens the database at path, creating or upgrading it.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_pragma=journal_mode(wal)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// One connection serialises writers, and keeps pragmas in force.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, q: db, watch: &watch{rev: 1, changed: make(chan struct{})}, types: newTypes(), blobs: filepath.Join(filepath.Dir(path), "blobs")}
	if err := s.migrate(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return &NewerError{Has: v, Knows: len(migrations)}
	}
	if v < len(migrations) {
		var tables int
		if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
			return err
		}
		// A new database has no user tables yet. Any existing schema is worth
		// keeping before it is changed, even when its tables have no rows.
		if v > 0 || tables > 0 {
			if err := s.backup(v); err != nil {
				return &BackupError{Version: v, Err: err}
			}
		}
	}
	for ; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			return errors.Join(fmt.Errorf("migration %d: %w", v+1, err), tx.Rollback())
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			return errors.Join(err, tx.Rollback())
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	_ = s.pruneBackups()
	return nil
}

// backup keeps a copy of the database as it is now, at the given version. The
// copy an earlier attempt left may be older than the data, because the user may
// have worked on with the old version since, so it is always replaced, and only
// by a new one that is complete, checked and on the disk.
func (s *Store) backup(version int) error {
	path := s.dbPath()
	if _, err := os.Stat(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	unfinished := "." + filepath.Base(path) + ".backup-"
	// A core that was killed while it wrote a copy left it here.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), unfinished) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}

	tmpDir, err := os.MkdirTemp(dir, unfinished+"*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	tmpPath := filepath.Join(tmpDir, "core.db")
	quoted := strings.ReplaceAll(tmpPath, "'", "''")
	if _, err := s.db.Exec("VACUUM INTO '" + quoted + "'"); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := checkBackup(tmpPath, version); err != nil {
		return fmt.Errorf("the new copy is not usable: %w", err)
	}
	if err := syncPath(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, fmt.Sprintf("%s.backup-v%d", path, version)); err != nil {
		return err
	}
	return syncPath(dir)
}

// syncPath has the system write a file, or the names in a directory, to the disk.
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (s *Store) dbPath() string {
	return s.path
}

// checkBackup says what is wrong with a copy, if anything.
func checkBackup(path string, version int) error {
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var got int
	if err := db.QueryRow("PRAGMA user_version").Scan(&got); err != nil {
		return err
	}
	if got != version {
		return fmt.Errorf("it has version %d, and not %d", got, version)
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("integrity check: %s", integrity)
	}
	return nil
}

func (s *Store) pruneBackups() error {
	path := s.dbPath()
	matches, err := filepath.Glob(path + ".backup-v*")
	if err != nil {
		return err
	}
	type backup struct {
		path    string
		version int
	}
	backups := make([]backup, 0, len(matches))
	for _, match := range matches {
		n, ok := strings.CutPrefix(match, path+".backup-v")
		version, err := strconv.Atoi(n)
		if !ok || err != nil || version < 0 {
			continue
		}
		backups = append(backups, backup{match, version})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].version > backups[j].version })
	if len(backups) <= backupKeep {
		return nil
	}
	for _, old := range backups[backupKeep:] {
		if err := os.Remove(old.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Tx runs fn in a transaction: all it does through the store it is given is
// kept, or nothing. fn must not use the store Tx was called on, which waits
// for the transaction to end.
func (s *Store) Tx(fn func(tx *Store) error) error {
	if s.db == nil {
		return fn(s) // already in one
	}
	t, err := s.db.Begin()
	if err != nil {
		return err
	}
	tx := &Store{q: t, watch: s.watch, types: s.types, blobs: s.blobs}
	done := false
	defer func() {
		if !done {
			_ = t.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	done = true
	if err := t.Commit(); err != nil {
		return err
	}
	if tx.dirty {
		s.touch()
	}
	return nil
}

// Rev is the number of the latest change.
func (s *Store) Rev() int64 {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	return s.watch.rev
}

// Wait returns once something changed after rev, or ctx ends.
func (s *Store) Wait(ctx context.Context, rev int64) int64 {
	for {
		s.watch.mu.Lock()
		now, ch := s.watch.rev, s.watch.changed
		s.watch.mu.Unlock()
		if now != rev {
			return now
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return now
		}
	}
}

func (s *Store) touch() {
	if s.db == nil {
		s.dirty = true
		return
	}
	s.watch.mu.Lock()
	s.watch.rev++
	close(s.watch.changed)
	s.watch.changed = make(chan struct{})
	s.watch.mu.Unlock()
}

// Exec runs a statement that changes the database.
func (s *Store) Exec(query string, args ...any) error {
	_, err := s.q.Exec(query, args...)
	if err == nil {
		s.touch()
	}
	return err
}

// Row is a struct stored as a row: its fields are columns by their db tag,
// and fields that are structs, slices or maps are JSON.
type Row interface{ table() string }

type column struct {
	name  string
	index int
	json  bool
}

var columnsOf sync.Map

func columns(t reflect.Type) []column {
	if c, ok := columnsOf.Load(t); ok {
		return c.([]column)
	}
	var cols []column
	for i := range t.NumField() {
		f := t.Field(i)
		if name := f.Tag.Get("db"); name != "" {
			k := f.Type.Kind()
			cols = append(cols, column{name, i, k == reflect.Struct || k == reflect.Slice || k == reflect.Map})
		}
	}
	columnsOf.Store(t, cols)
	return cols
}

func values(v reflect.Value, cols []column) ([]any, error) {
	out := make([]any, len(cols))
	for i, c := range cols {
		f := v.Field(c.index).Interface()
		if c.json {
			b, err := json.Marshal(f)
			if err != nil {
				return nil, err
			}
			f = string(b)
		}
		out[i] = f
	}
	return out, nil
}

// Insert adds the row r points to and sets its ID, the first column.
func Insert[T Row](s *Store, r *T) error {
	v := reflect.ValueOf(r).Elem()
	cols := columns(v.Type())[1:]
	args, err := values(v, cols)
	if err != nil {
		return err
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.name
	}
	res, err := s.q.Exec("INSERT INTO "+(*r).table()+" ("+strings.Join(names, ", ")+") VALUES (?"+strings.Repeat(", ?", len(cols)-1)+")", args...)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	v.Field(0).SetInt(id)
	s.touch()
	return nil
}

// Update writes the named columns of r, or all of them.
func Update[T Row](s *Store, r *T, only ...string) error {
	v := reflect.ValueOf(r).Elem()
	all := columns(v.Type())
	var cols []column
	for _, c := range all[1:] {
		if len(only) == 0 || slices.Contains(only, c.name) {
			cols = append(cols, c)
		}
	}
	if len(only) > 0 && len(cols) != len(only) {
		return fmt.Errorf("%s: unknown column in %v", (*r).table(), only)
	}
	args, err := values(v, cols)
	if err != nil {
		return err
	}
	set := make([]string, len(cols))
	for i, c := range cols {
		set[i] = c.name + " = ?"
	}
	return s.Exec("UPDATE "+(*r).table()+" SET "+strings.Join(set, ", ")+" WHERE id = ?", append(args, v.Field(0).Interface())...)
}

// Find returns the rows matching the clause that follows the table's name,
// such as "WHERE status = ? ORDER BY id".
func Find[T Row](s *Store, clause string, args ...any) ([]T, error) {
	var zero T
	t := reflect.TypeOf(zero)
	cols := columns(t)
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.name
	}
	rows, err := s.q.Query("SELECT "+strings.Join(names, ", ")+" FROM "+zero.table()+" "+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var r T
		v := reflect.ValueOf(&r).Elem()
		dst := make([]any, len(cols))
		raw := make([]string, len(cols))
		for i, c := range cols {
			if c.json {
				dst[i] = &raw[i]
			} else {
				dst[i] = v.Field(c.index).Addr().Interface()
			}
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		for i, c := range cols {
			if c.json {
				if err := json.Unmarshal([]byte(raw[i]), v.Field(c.index).Addr().Interface()); err != nil {
					return nil, fmt.Errorf("%s.%s: %w", zero.table(), c.name, err)
				}
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// One returns the first row matching the clause, or ErrNotFound.
func One[T Row](s *Store, clause string, args ...any) (T, error) {
	var zero T
	rows, err := Find[T](s, clause+" LIMIT 1", args...)
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 {
		return zero, fmt.Errorf("%s: %w", strings.TrimSuffix(zero.table(), "s"), ErrNotFound)
	}
	return rows[0], nil
}

// Get returns the row with the ID.
func Get[T Row](s *Store, id int64) (T, error) { return One[T](s, "WHERE id = ?", id) }

// Setting reads a setting, or "" when it is not set.
func (s *Store) Setting(key string) string {
	var v string
	_ = s.q.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	return v
}

// SetSetting writes a setting.
func (s *Store) SetSetting(key, value string) error {
	return s.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, value)
}

// Now is the current time as the database keeps it, which sorts as text.
func Now() string { return Stamp(time.Now()) }

// Stamp is a time as the database keeps it.
func Stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// Since is how long ago a stamp was; an empty one was long ago.
func Since(stamp string) time.Duration {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return 1 << 62
	}
	return time.Since(t)
}
