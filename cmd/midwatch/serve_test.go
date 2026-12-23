package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/launch"
	"github.com/saltbo/midwatch/internal/store"
)

func setVersion(t *testing.T, dir home.Dir, v string) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+dir.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA user_version = " + v); err != nil {
		t.Fatal(err)
	}
}

func TestServeLeavesWordOfWhyItEnded(t *testing.T) {
	t.Setenv("SHELL", "")
	t.Setenv("MIDWATCH_T3_HOME", t.TempDir())
	dir := home.Dir(t.TempDir())
	db, err := store.Open(dir.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	setVersion(t, dir, "99")
	if err := serve(t.Context(), dir); err == nil {
		t.Fatal("it runs on a newer database")
	}
	newer := launch.Read(dir.Launch())
	if newer.State != launch.Failed || newer.Reason != launch.Newer || newer.Alive {
		t.Fatalf("%+v", newer)
	}

	if os.Getuid() != 0 {
		setVersion(t, dir, "0") // an update is due
		if err := os.Chmod(string(dir), 0o500); err != nil {
			t.Fatal(err)
		}
		err := serve(t.Context(), dir)
		if e := os.Chmod(string(dir), 0o700); e != nil {
			t.Fatal(e)
		}
		if r := launch.Read(dir.Launch()); err == nil || r.State != launch.Failed || r.Reason == "" || r.Cause != launch.ReadOnly || r.ID == newer.ID {
			t.Fatalf("%v: %+v", err, r)
		}
	}

	// The cause is gone: it runs, and the old errors with it.
	setVersion(t, dir, "1")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, dir) }()
	for end := time.Now().Add(20 * time.Second); launch.Read(dir.Launch()).State != launch.Up; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not up: %+v", launch.Read(dir.Launch()))
		}
	}
	c, err := api.Dial(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Call(ctx, "ping", struct{}{}, nil); err != nil {
		t.Error(err)
	}
	if r := launch.Read(dir.Launch()); !r.Alive || r.Failure != (launch.Failure{}) {
		t.Errorf("%+v", r)
	}
	stop()
	<-done
	if r := launch.Read(dir.Launch()); r.State != launch.Stopped || r.Alive {
		t.Errorf("asked to stop: %+v", r)
	}
}
