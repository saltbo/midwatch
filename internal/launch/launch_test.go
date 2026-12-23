package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ncruces/go-sqlite3"

	"github.com/saltbo/midwatch/internal/store"
)

func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	if r := Read(path); r.ID != "" || r.Alive {
		t.Fatalf("a run out of nowhere: %+v", r)
	}
	first := Begin(path)
	was := Read(path)
	if was.State != Starting || !was.Alive || was.ID == "" || was.Began.IsZero() {
		t.Fatalf("starting: %+v", was)
	}
	first.Up()
	if r := Read(path); r.State != Up || !r.Alive || r.ID != was.ID {
		t.Fatalf("up: %+v", r)
	}
	first.Fail(Failure{Reason: Backup, Cause: Full, Error: "no space"})
	if r := Read(path); r.State != Failed || r.Alive || r.Failure != (Failure{Backup, Full, "no space"}) {
		t.Fatalf("failed: %+v", r)
	}
	// The next run begins with nothing of the one before.
	next := Begin(path)
	if r := Read(path); r.State != Starting || r.ID == was.ID || r.Failure != (Failure{}) {
		t.Fatalf("the next: %+v", r)
	}
	next.Stop()
	if r := Read(path); r.State != Stopped || r.Alive || r.Error != "" {
		t.Fatalf("stopped: %+v", r)
	}
}

func TestRecordOfARunThatWasKilled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	_ = Begin(path).file.Close() // as the system does with the files of a dead process
	if r := Read(path); r.State != Starting || r.Alive {
		t.Fatalf("%+v", r)
	}
}

func TestSecondCoreLeavesTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	first := Begin(path)
	defer first.Stop()
	first.Up()
	was := Read(path)
	second := Begin(path)
	second.Fail(Failure{Error: "Midwatch is already running"})
	if r := Read(path); r != was {
		t.Fatalf("%+v became %+v", was, r)
	}
}

func TestRecordKeepsItsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	for _, e := range []string{"short", strings.Repeat("\x01", 9000), strings.Repeat("错", 9000), "two\nlines <&>"} {
		Begin(path).Fail(Failure{Error: e})
		if i, err := os.Stat(path); err != nil || i.Size() != size || i.Mode().Perm() != 0o600 {
			t.Fatalf("%v, %v", i, err)
		}
		if r := Read(path); r.State != Failed || !strings.HasPrefix(e, strings.TrimSuffix(r.Error, "…")) || r.Error == "" {
			t.Errorf("%.20q came back as %+v", e, r)
		}
	}
}

func TestReadStrangeRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.json")
	for _, text := range []string{"", "nonsense", `{"id": 5}`, `{"id":"x","state":"fai`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := Read(path); r.ID != "" {
			t.Errorf("%q: %+v", text, r)
		}
		Begin(path).Stop()
		if r := Read(path); r.State != Stopped {
			t.Errorf("%q could not be replaced: %+v", text, r)
		}
	}
}

func readOnly(t *testing.T) string {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	dir := t.TempDir()
	Begin(filepath.Join(dir, "launch.json")).Stop()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

func TestReadOnlyFolder(t *testing.T) {
	dir := readOnly(t)
	path := filepath.Join(dir, "launch.json")
	f := Explain(dir, &store.BackupError{Version: 1, Err: fmt.Errorf("mkdir: %w", syscall.EACCES)})
	Begin(path).Fail(f)
	if r := Read(path); r.Reason != Backup || r.Cause != ReadOnly {
		t.Errorf("%+v", r)
	}
	// Without a record there, the core still runs, and the app finds out alone.
	Begin(filepath.Join(dir, "other.json")).Fail(f)
	if f := Explain(dir, nil); f.Reason != Write || f.Cause != ReadOnly {
		t.Errorf("%+v", f)
	}
}

func TestExplain(t *testing.T) {
	fine := t.TempDir()
	for _, x := range []struct {
		name          string
		err           error
		reason, cause string
	}{
		{"nothing", nil, "", ""},
		{"newer", fmt.Errorf("open: %w", &store.NewerError{Has: 9, Knows: 1}), Newer, ""},
		{"backup, full", &store.BackupError{Version: 1, Err: sqlite3.FULL}, Backup, Full},
		{"backup, full by the system", &store.BackupError{Version: 1, Err: syscall.ENOSPC}, Backup, Full},
		{"backup, unusable", &store.BackupError{Version: 1, Err: errors.New("integrity check: x")}, Backup, ""},
		{"full", errors.Join(sqlite3.FULL, errors.New("close")), Write, Full},
		{"a file of its own", &os.PathError{Op: "open", Path: "owner.token", Err: syscall.EACCES}, "", ""},
		{"anything", errors.New("a database is from a newer Midwatch, disk full"), "", ""},
	} {
		f := Explain(fine, x.err)
		if f.Reason != x.reason || f.Cause != x.cause || x.err != nil && f.Error != x.err.Error() {
			t.Errorf("%s: %+v", x.name, f)
		}
	}
	if left, _ := os.ReadDir(fine); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if f := Explain(filepath.Join(fine, "gone"), nil); f != (Failure{}) {
		t.Errorf("no folder: %+v", f)
	}
}
