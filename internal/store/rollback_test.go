package store

import (
	"bufio"
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const nextMigration = "ALTER TABLE settings ADD COLUMN migration_marker TEXT NOT NULL DEFAULT ''; CREATE TABLE extra (id INTEGER PRIMARY KEY)"

// withMigration makes this program one version newer, with the migration given.
func withMigration(t *testing.T, sql string) (older func()) {
	t.Helper()
	old := migrations
	migrations = append(old[:len(old):len(old)], sql)
	older = func() { migrations = old }
	t.Cleanup(older)
	return older
}

func mustOpen(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustSet(t *testing.T, s *Store, key, value string) {
	t.Helper()
	if err := s.SetSetting(key, value); err != nil {
		t.Fatal(err)
	}
}

// settingIn reads a setting from a copy, without changing the copy.
func settingIn(t *testing.T, path, key string) string {
	t.Helper()
	if err := checkBackup(path, 1); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	all := rowsOf(t, "file:"+path+"?mode=ro")
	return all[key]
}

func rowsOf(t *testing.T, uri string) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite3", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT key, value FROM settings")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	all := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		all[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return all
}

func leftovers(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.Contains(e.Name(), ".backup-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestBackupHasWhatWasWrittenSinceAnEarlierOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s := mustOpen(t, path)
	mustSet(t, s, "first", "before the failed update")
	s.Close()

	older := withMigration(t, "this is not a migration")
	if _, err := Open(path); err == nil {
		t.Fatal("an invalid migration succeeded")
	}
	older()
	s = mustOpen(t, path)
	mustSet(t, s, "weeks", "of work with the old version")
	s.Close()

	withMigration(t, nextMigration)
	s = mustOpen(t, path)
	mustSet(t, s, "after", "the update")
	copied := path + ".backup-v1"
	if got := settingIn(t, copied, "weeks"); got != "of work with the old version" {
		t.Fatalf("the copy lacks what was written since the first attempt: %q", got)
	}
	if got := settingIn(t, copied, "first"); got != "before the failed update" {
		t.Fatalf("first = %q", got)
	}
	if got := settingIn(t, copied, "after"); got != "" {
		t.Fatalf("the copy has what was written after the update: %q", got)
	}
}

func TestFailingUpdateKeepsOneBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s := mustOpen(t, path)
	mustSet(t, s, "k", "v")
	s.Close()
	// What a core leaves that is killed while it writes a copy.
	half := filepath.Join(filepath.Dir(path), ".core.db.backup-123")
	if err := os.Mkdir(half, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(half, "core.db"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	withMigration(t, "this is not a migration")
	for range 4 {
		if _, err := Open(path); err == nil {
			t.Fatal("an invalid migration succeeded")
		}
		if got := leftovers(t, path); len(got) != 1 || got[0] != "core.db.backup-v1" {
			t.Fatalf("copies = %v", got)
		}
	}
	if got := settingIn(t, path+".backup-v1", "k"); got != "v" {
		t.Fatalf("k = %q", got)
	}
}

// spoilEnd overwrites the last pages of a database, where its newest rows are.
func spoilEnd(t *testing.T, path string, pageSize int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xff}, int(20*pageSize)), end-20*pageSize); err != nil {
		t.Fatal(err)
	}
}

func TestUnusableNewCopyLeavesTheEarlierOne(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, s *Store, dir string){
		// The copy breaks off at a page that cannot be read.
		"is half written": func(t *testing.T, s *Store, dir string) {
			for i := range 400 {
				mustSet(t, s, fmt.Sprint("filler", i), strings.Repeat("x", 1000))
			}
			var busy, inWAL, moved, pageSize int64
			if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &inWAL, &moved); err != nil || busy != 0 {
				t.Fatal(busy, err)
			}
			if err := s.db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
				t.Fatal(err)
			}
			spoilEnd(t, filepath.Join(dir, "core.db"), pageSize)
			if _, err := s.db.Exec("PRAGMA shrink_memory"); err != nil {
				t.Fatal(err)
			}
		},
		"cannot be written": func(t *testing.T, s *Store, dir string) {
			if os.Geteuid() == 0 {
				t.Skip("root may write anywhere")
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
		},
		// Another core took the database to the next version meanwhile.
		"is of another version": func(t *testing.T, s *Store, dir string) {
			if _, err := s.db.Exec("PRAGMA user_version = 2"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "core.db")
			s := mustOpen(t, path)
			mustSet(t, s, "k", "earlier")
			if err := s.backup(1); err != nil {
				t.Fatal(err)
			}
			mustSet(t, s, "k", "later")
			spoil(t, s, filepath.Dir(path))
			if err := s.backup(1); err == nil {
				t.Fatal("an unusable copy was taken for a good one")
			}
			if got := settingIn(t, path+".backup-v1", "k"); got != "earlier" {
				t.Fatalf("the earlier copy has k = %q", got)
			}
			if got := leftovers(t, path); len(got) != 1 {
				t.Fatalf("copies = %v", got)
			}
			if name == "is of another version" {
				return // nothing is left to migrate
			}
			withMigration(t, nextMigration)
			if err := s.migrate(); err == nil || !strings.Contains(err.Error(), "backup before migration") {
				t.Fatalf("migrated without a copy: %v", err)
			}
			var version int
			if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
				t.Fatalf("version = %d, %v", version, err)
			}
		})
	}
}

func TestCheckBackupFindsDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s := mustOpen(t, path)
	for i := range 400 {
		mustSet(t, s, fmt.Sprint("k", i), strings.Repeat("x", 1000))
	}
	s.Close()
	if err := checkBackup(path, 1); err != nil {
		t.Fatal(err)
	}
	spoilEnd(t, path, 4096)
	if err := checkBackup(path, 1); err == nil {
		t.Fatal("a damaged copy passed for a good one")
	}
}

const updatedCore = "MIDWATCH_TEST_UPDATED_CORE"

// TestUpdatedCore is no test: it is the updated core that the next one kills.
func TestUpdatedCore(t *testing.T) {
	path := os.Getenv(updatedCore)
	if path == "" {
		t.Skip("only for TestReadmeLeadsBackAfterAKill")
	}
	withMigration(t, nextMigration)
	s := mustOpen(t, path)
	for i := range 40 {
		mustSet(t, s, fmt.Sprint("new", i), strings.Repeat("n", 500))
	}
	fmt.Println("ready")
	select {}
}

// readmeCommands are the commands both editions of the README give for the way back.
func readmeCommands(t *testing.T) string {
	t.Helper()
	var found []string
	for _, name := range []string{"README.md", "README.zh-CN.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range strings.Split(string(b), "```sh\n")[1:] {
			if block, _, _ = strings.Cut(block, "```"); strings.Contains(block, ".backup-v") {
				found = append(found, block)
			}
		}
	}
	if len(found) != 2 || found[0] != found[1] {
		t.Fatalf("the two READMEs do not give the same commands once each: %q", found)
	}
	return found[0]
}

func TestReadmeLeadsBackAfterAKill(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	s := mustOpen(t, path)
	for i := range 200 {
		mustSet(t, s, fmt.Sprint("old", i), strings.Repeat("o", 300))
	}
	s.Close()
	before := rowsOf(t, "file:"+path+"?mode=ro")

	core := exec.Command(os.Args[0], "-test.run=^TestUpdatedCore$")
	core.Env = append(os.Environ(), updatedCore+"="+path)
	out, err := core.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Start(); err != nil {
		t.Fatal(err)
	}
	lines, ready := bufio.NewScanner(out), false
	for !ready && lines.Scan() {
		ready = lines.Text() == "ready"
	}
	_ = core.Process.Kill()
	_ = core.Wait()
	if !ready {
		t.Fatal("the updated core did not come up")
	}
	for _, name := range []string{path + "-wal", path + "-shm"} {
		if info, err := os.Stat(name); err != nil || info.Size() == 0 {
			t.Fatalf("the kill left no %s: %v", name, err)
		}
	}

	commands := readmeCommands(t)
	run := func() error {
		sh := exec.Command("sh", "-c", commands)
		sh.Env = append(os.Environ(), "MIDWATCH_HOME="+dir)
		out, err := sh.CombinedOutput()
		t.Logf("%s", out)
		return err
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, path) // as the older version, which knows no second migration
	if got := s.Setting("old7"); got != before["old7"] {
		t.Fatalf("old7 = %q", got)
	}
	s.Close()
	if err := checkBackup(path, 1); err != nil {
		t.Fatal(err)
	}
	if got := rowsOf(t, "file:"+path+"?mode=ro"); !maps.Equal(got, before) {
		t.Fatalf("%d settings came back, not the %d from before the update", len(got), len(before))
	}

	// Nothing of the updated database is lost, with what was only in its WAL.
	withMigration(t, nextMigration)
	updated := mustOpen(t, filepath.Join(dir, "updated", "core.db"))
	if got := updated.Setting("new39"); got != strings.Repeat("n", 500) {
		t.Fatalf("new39 = %q in the updated database", got)
	}
	updated.Close()

	// After a second update, the same commands must not write over the first.
	mustOpen(t, path).Close()
	if err := run(); err == nil {
		t.Fatal("the commands ran over a folder that was there")
	}
	for _, name := range []string{path, path + ".backup-v1"} {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
}
