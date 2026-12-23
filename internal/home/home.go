// Package home knows where Midwatch keeps its files.
package home

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
)

// Dir is Midwatch's data directory.
type Dir string

// Default is MIDWATCH_HOME, or ~/.midwatch.
func Default() (Dir, error) {
	if d := os.Getenv("MIDWATCH_HOME"); d != "" {
		abs, err := filepath.Abs(d)
		return Dir(abs), err
	}
	h, err := os.UserHomeDir()
	return Dir(filepath.Join(h, ".midwatch")), err
}

func (d Dir) join(parts ...string) string {
	return filepath.Join(append([]string{string(d)}, parts...)...)
}

// Make creates the directory, for the user alone.
func (d Dir) Make() error { return os.MkdirAll(string(d), 0o700) }

// DB is the database.
func (d Dir) DB() string { return d.join("core.db") }

// LegacyDB is the database used by Midwatch 0.1.x. It is only used to notice
// an upgrade; the current core never opens it.
func (d Dir) LegacyDB() string { return d.join("midwatch.db") }

// Socket is where the core listens. Systems allow a socket's path about a
// hundred bytes, so a data directory deeper than that has it elsewhere.
func (d Dir) Socket() string {
	p := d.join("midwatch.sock")
	if len(p) < 100 {
		return p
	}
	sum := sha256.Sum256([]byte(d))
	return filepath.Join(os.TempDir(), "midwatch-"+hex.EncodeToString(sum[:6])+".sock")
}

// OwnerToken is the file with the token of the user's own programs.
func (d Dir) OwnerToken() string { return d.join("owner.token") }

// Launch is the record of the core's latest run.
func (d Dir) Launch() string { return d.join("launch.json") }

// Log is the core's log.
func (d Dir) Log() string { return d.join("midwatch.log") }

// Fleet is the folder of a fleet's captain, who works in the folders chat,
// office and toolbox in it.
func (d Dir) Fleet(id int64, parts ...string) string {
	return d.join(append([]string{"fleets", strconv.FormatInt(id, 10)}, parts...)...)
}

// Session is where a crew member finds its tool, which must not lie among the
// files it works on.
func (d Dir) Session(id int64) string { return d.join("s", strconv.FormatInt(id, 10)) }

// Work is the folder of a job that has no repository.
func (d Dir) Work(job int64) string { return d.join("work", strconv.FormatInt(job, 10)) }

// Repo is Midwatch's own clone of a repository, one for each project that has it.
func (d Dir) Repo(id int64, name string) string {
	return d.join("repos", strconv.FormatInt(id, 10), name)
}

// Claude is where the direct Claude Code runtime keeps its conversations.
func (d Dir) Claude() string { return d.join("claude") }
