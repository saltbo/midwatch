package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationBackupCanRestoreOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("before", "kept in WAL"); err != nil {
		t.Fatal(err)
	}
	blob, err := s.keep("正文仍与旧数据库对应")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("blob", blob); err != nil {
		t.Fatal(err)
	}
	old := migrations
	migrations = append(old, "ALTER TABLE settings ADD COLUMN migration_marker TEXT NOT NULL DEFAULT ''")
	t.Cleanup(func() { migrations = old })
	if err := s.migrate(); err != nil {
		t.Fatal(err)
	}
	if got := s.Setting("before"); got != "kept in WAL" {
		t.Fatalf("migrated setting = %q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	backup := path + ".backup-v1"
	if info, err := os.Stat(backup); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("backup = %s, %v", backup, err)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if backupInfo, err := os.Stat(backup); err != nil || backupInfo.Mode().Perm() != 0o600 || backupInfo.Mode().Perm()&^info.Mode().Perm() != 0 {
		t.Fatalf("backup permissions %o are wider than database %o", backupInfo.Mode().Perm(), info.Mode().Perm())
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	migrations = old
	restored, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got := restored.Setting("before"); got != "kept in WAL" {
		t.Fatalf("restored setting = %q", got)
	}
	if got, err := restored.Blob(restored.Setting("blob")); err != nil || got != "正文仍与旧数据库对应" {
		t.Fatalf("restored blob = %q, %v", got, err)
	}
}

func TestNewDatabaseDoesNotMakeBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(path + ".backup-v*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("new database made backups: %v", matches)
	}
}

func TestDatabaseWithoutMigrationDoesNotMakeBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("existing", "data"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(path + ".backup-v*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("database without migration made backups: %v", matches)
	}
}

func TestMigrationBackupFailureLeavesDatabaseUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := migrations
	migrations = append(old, "ALTER TABLE settings ADD COLUMN migration_marker TEXT NOT NULL DEFAULT ''")
	defer func() { migrations = old }()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	err = s.migrate()
	if err == nil || !strings.Contains(err.Error(), "VACUUM") && !strings.Contains(err.Error(), "backup") {
		t.Fatalf("migration error = %v", err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 1 {
		t.Fatalf("version changed after failed backup: %d", version)
	}
}

func TestRepeatedFailedMigrationReusesBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := migrations
	migrations = append(old, "this is not a migration")
	defer func() { migrations = old }()
	for range 2 {
		if err := s.migrate(); err == nil {
			t.Fatal("invalid migration succeeded")
		}
	}
	matches, err := filepath.Glob(path + ".backup-v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("repeated failure made %d version-one backups", len(matches))
	}
}

func TestPruneBackupsKeepsLatestThree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 1; i <= 5; i++ {
		name := path + ".backup-v" + string(rune('0'+i))
		if err := os.WriteFile(name, []byte("backup"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.pruneBackups(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		name := path + ".backup-v" + string(rune('0'+i))
		_, err := os.Stat(name)
		if (i <= 2) != os.IsNotExist(err) {
			t.Fatalf("backup v%d exists = %v", i, err == nil)
		}
	}
}
