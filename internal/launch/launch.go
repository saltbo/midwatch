// Package launch is how the app learns what became of a core that does not
// answer. Each run of the core keeps a small record in the data directory: that
// it is starting, that it is up, or why it ended.
package launch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/ncruces/go-sqlite3"
	"golang.org/x/sys/unix"

	"github.com/saltbo/midwatch/internal/store"
)

// How a run stands. One that says Starting and is not alive ended without a word.
const (
	Starting = "starting"
	Up       = "up"
	Failed   = "failed"
	Stopped  = "stopped" // it was asked to
)

// Why a core cannot run. Anything else has only its error.
const (
	Newer  = "newer"  // the database is from a newer version
	Backup = "backup" // the copy that comes before an update of the database failed
	Write  = "write"  // nothing can be written in the data directory
)

// What keeps it from writing, where that is known.
const (
	Full     = "full"
	ReadOnly = "readonly"
)

// Failure is why a core ended, or could not be started.
type Failure struct {
	Reason string `json:"reason,omitempty"`
	Cause  string `json:"cause,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Run is one run of the core.
type Run struct {
	ID    string    `json:"id"` // "" when no run is known
	Began time.Time `json:"began"`
	State string    `json:"state"`
	Failure
	Alive bool `json:"-"`
}

const (
	// size is that of the record, always. What replaces a block that is there
	// needs no space, so it can be written when the disk is full, and in a
	// directory that became read-only.
	size = 4096
	// maxError is as much of an error as surely fits, however it is escaped.
	maxError = 500
	// A reader holds the lock for a moment.
	lockTries = 50
	lockPause = 20 * time.Millisecond
)

// Record is the record of the run it was made by, which holds its lock for as
// long as it lives. A nil file keeps nothing: the core must run without.
type Record struct {
	file *os.File
	run  Run
}

// Begin starts the record of this run. When another core lives, the record is
// that core's, and stays as it is.
func Begin(path string) *Record {
	now := time.Now()
	r := &Record{run: Run{ID: fmt.Sprintf("%d-%d", now.UnixNano(), os.Getpid()), Began: now, State: Starting}}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return r
	}
	for range lockTries {
		if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
			r.file = f
			r.write()
			return r
		}
		time.Sleep(lockPause)
	}
	_ = f.Close()
	return r
}

// Up says that the core runs.
func (r *Record) Up() {
	r.run.State = Up
	r.write()
}

// Stop says that the core ended as it was asked to.
func (r *Record) Stop() { r.end(Stopped, Failure{}) }

// Fail says why the core ended.
func (r *Record) Fail(f Failure) { r.end(Failed, f) }

func (r *Record) end(state string, f Failure) {
	r.run.State, r.run.Failure = state, f
	r.write()
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
}

func (r *Record) write() {
	if r.file == nil {
		return
	}
	run := r.run
	if e := []rune(run.Error); len(e) > maxError {
		run.Error = string(e[:maxError]) + "…"
	}
	b, err := json.Marshal(run)
	if err != nil || len(b) >= size {
		return
	}
	_, _ = r.file.WriteAt(append(b, bytes.Repeat([]byte("\n"), size-len(b))...), 0)
}

// Read is the latest run, as far as its record tells.
func Read(path string) Run {
	f, err := os.Open(path)
	if err != nil {
		return Run{}
	}
	defer f.Close()
	// The lock comes first: what a run that has ended wrote does not change.
	alive := errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
	for range 3 {
		var run Run
		b, err := io.ReadAll(io.NewSectionReader(f, 0, size))
		if err == nil && json.Unmarshal(b, &run) == nil {
			run.Alive = alive
			return run
		}
		time.Sleep(lockPause) // it was being written
	}
	return Run{}
}

// Explain finds the reason in an error by what it is, not by its words. Without
// an error it looks whether the data directory is what stands in the way.
func Explain(dir string, err error) Failure {
	if err == nil {
		if c := blocked(dir); c != "" {
			return Failure{Reason: Write, Cause: c}
		}
		return Failure{}
	}
	f := Failure{Error: err.Error()}
	var newer *store.NewerError
	if errors.As(err, &newer) {
		f.Reason = Newer
		return f
	}
	switch {
	case is(err, sqlite3.FULL, syscall.ENOSPC, syscall.EDQUOT):
		f.Cause = Full
	case is(err, sqlite3.CANTOPEN, sqlite3.READONLY, sqlite3.IOERR, sqlite3.PERM, syscall.EACCES, syscall.EPERM, syscall.EROFS):
		// These say that something went wrong with a file, and not which.
		f.Cause = blocked(dir)
	}
	var backup *store.BackupError
	if errors.As(err, &backup) {
		f.Reason = Backup
	} else if f.Cause != "" {
		f.Reason = Write
	}
	return f
}

func is(err error, any ...error) bool {
	for _, x := range any {
		if errors.Is(err, x) {
			return true
		}
	}
	return false
}

// blocked tries to write in the directory, and says what keeps it from that.
func blocked(dir string) string {
	f, err := os.CreateTemp(dir, ".try-*")
	if err == nil {
		_, err = f.Write(make([]byte, 64<<10))
		err = errors.Join(err, f.Sync(), f.Close(), os.Remove(f.Name()))
	}
	switch {
	case is(err, syscall.ENOSPC, syscall.EDQUOT):
		return Full
	case is(err, syscall.EACCES, syscall.EPERM, syscall.EROFS):
		return ReadOnly
	}
	return ""
}
