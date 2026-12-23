package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/launch"
)

// The service is never touched here: what would install it is a stand-in.
func TestInstall(t *testing.T) {
	from, dir := filepath.Join(t.TempDir(), "midwatch"), home.Dir(t.TempDir())
	bin := filepath.Join(string(dir), "bin", "midwatch")
	var asked []string
	var out string
	var fail error
	run := func(_ context.Context, bin string, args ...string) ([]byte, error) {
		asked = append([]string{bin}, args...)
		return []byte(out), fail
	}
	if err := install(t.Context(), from, dir, run); !errors.Is(err, os.ErrNotExist) || asked != nil {
		t.Fatalf("an app without a core: %v, %q", err, asked)
	}
	for _, core := range []string{"one", "two"} {
		if err := os.WriteFile(from, []byte(core), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := install(t.Context(), from, dir, run); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(bin); err != nil || string(b) != core {
			t.Errorf("the core is %q, %v", b, err)
		}
		if want := []string{bin, "service", "install"}; !reflect.DeepEqual(asked, want) {
			t.Errorf("asked %q", asked)
		}
	}
	fail = errors.New("exit status 1")
	if err := install(t.Context(), from, dir, run); !errors.Is(err, fail) {
		t.Errorf("said nothing: %v", err)
	}
	out = "midwatch: launchctl bootstrap: it is disabled\n"
	if err := install(t.Context(), from, dir, run); err == nil || err.Error() != "midwatch: launchctl bootstrap: it is disabled" {
		t.Errorf("said why: %v", err)
	}
}

func TestInstallInAReadOnlyFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write anywhere")
	}
	from, dir := filepath.Join(t.TempDir(), "midwatch"), home.Dir(t.TempDir())
	if err := os.WriteFile(from, []byte("core"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(string(dir), 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(string(dir), 0o700)
	err := install(t.Context(), from, dir, func(context.Context, string, ...string) ([]byte, error) {
		t.Error("the service was touched")
		return nil, nil
	})
	if f := launch.Explain(string(dir), err); f.Reason != launch.Write || f.Cause != launch.ReadOnly {
		t.Errorf("%v: %+v", err, f)
	}
}
