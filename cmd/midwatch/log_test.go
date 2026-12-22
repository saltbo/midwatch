package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openLogTestFile(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func openLogTestFileWithoutAppend(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestBoundedLogTrimKeepsNewestWholeLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\nfive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := openLogTestFile(t, path)
	log := newBoundedLog(logFile, path, 12)
	if err := log.Trim(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "five\n" {
		t.Fatalf("trimmed log = %q", got)
	}
	if len(got) > 12 {
		t.Fatalf("trimmed log is %d bytes", len(got))
	}
}

func TestBoundedLogTrimLeavesSmallFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	want := []byte("still small\n")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := openLogTestFile(t, path)
	log := newBoundedLog(logFile, path, 100)
	if err := log.Trim(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("small log changed to %q", got)
	}
}

func TestBoundedLogAppendAfterTrimHasNoHole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := openLogTestFile(t, path)
	log := newBoundedLog(logFile, path, 11)
	if err := log.Trim(); err != nil {
		t.Fatal(err)
	}
	if _, err := logFile.WriteString("after\n"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(string(got), '\x00') {
		t.Fatalf("trimmed log contains zero bytes: %q", got)
	}
	if string(got) != "four\nafter\n" {
		t.Fatalf("log after append = %q", got)
	}
}

func TestBoundedLogSetsAppendOnExistingDescriptor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := openLogTestFileWithoutAppend(t, path)
	bounded := newBoundedLog(logFile, path, 11)
	if err := bounded.Trim(); err != nil {
		t.Fatal(err)
	}
	if _, err := logFile.WriteString("after\n"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(string(got), '\x00') {
		t.Fatalf("trimmed log contains zero bytes: %q", got)
	}
	if string(got) != "four\nafter\n" {
		t.Fatalf("log after append = %q", got)
	}
}

func TestBoundedLogLoggerStaysBoundedAcrossTrims(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	logFile := openLogTestFile(t, path)
	bounded := newBoundedLog(logFile, path, 160)
	logger := slog.New(slog.NewTextHandler(bounded, nil))
	for i := 0; i < 30; i++ {
		logger.Info("line", "number", i)
		if i%3 == 2 {
			if err := bounded.Trim(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := bounded.Trim(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 160 {
		t.Fatalf("log is %d bytes", len(got))
	}
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if !strings.Contains(lines[len(lines)-1], "number=29") {
		t.Fatalf("last log line = %q", lines[len(lines)-1])
	}
}

func TestBoundedLogTrimOnlyWhenStderrIsLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	want := []byte("leave this file alone\n")
	if err := os.WriteFile(path, append(want, []byte(strings.Repeat("x", 100))...), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.log")
	stderr := openLogTestFile(t, other)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := newBoundedLog(stderr, path, 10).Trim(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("log changed while stderr pointed elsewhere")
	}

	missing := filepath.Join(dir, "missing.log")
	if err := newBoundedLog(stderr, missing, 10).Trim(); err != nil {
		t.Fatalf("missing log returned an error: %v", err)
	}
}

func TestBoundedLogRunStopsBeforeDirectStderrWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "midwatch.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := openLogTestFile(t, path)
	bounded := newBoundedLog(logFile, path, 11)
	if err := bounded.Trim(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		bounded.Run(ctx)
		close(done)
	}()
	<-done
	if _, err := logFile.WriteString("main error\n"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "four\nmain error\n" {
		t.Fatalf("log after stopped trimmer = %q", got)
	}
}
