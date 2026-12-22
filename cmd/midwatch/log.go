package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxLogSize   int64 = 4 << 20
	logTrimEvery       = 10 * time.Second
)

// boundedLog writes the core log and trims it without replacing the file.
// launchd keeps stderr open, so replacing the path would leave it writing to
// the old file.
type boundedLog struct {
	stderr *os.File
	path   string
	limit  int64
	mu     sync.Mutex
}

func newBoundedLog(stderr *os.File, path string, limit int64) *boundedLog {
	return &boundedLog{stderr: stderr, path: path, limit: limit}
}

func (l *boundedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stderr.Write(p)
}

// Trim keeps the newest complete lines in the log. It silently does nothing
// when stderr is not the log file, which is the usual case in a terminal.
func (l *boundedLog) Trim() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	stderrInfo, err := l.stderr.Stat()
	if err != nil {
		return err
	}
	logInfo, err := os.Stat(l.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(stderrInfo, logInfo) {
		return nil
	}
	if err := appendMode(l.stderr); err != nil {
		return err
	}
	if logInfo.Size() <= l.limit {
		return nil
	}

	keep := l.limit / 2
	if keep < 0 {
		keep = 0
	}
	start := logInfo.Size() - keep
	f, err := os.Open(l.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return err
	}
	tail, err := io.ReadAll(io.LimitReader(f, keep))
	if err != nil {
		return err
	}
	if start > 0 {
		var previous [1]byte
		if _, err := f.ReadAt(previous[:], start-1); err != nil {
			return err
		}
		if previous[0] != '\n' {
			if cut := bytes.IndexByte(tail, '\n'); cut >= 0 {
				tail = tail[cut+1:]
			} else {
				// A single line larger than the retained size cannot be kept
				// whole while honoring the bound.
				tail = nil
			}
		}
	}

	// Write the retained tail before shortening the file. If the process is
	// killed between these operations, the old suffix is still present.
	file, err := os.OpenFile(l.path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := writeAt(file, tail); err != nil {
		file.Close()
		return err
	}
	if err := file.Truncate(int64(len(tail))); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func writeAt(file *os.File, p []byte) error {
	for offset := 0; offset < len(p); {
		n, err := file.WriteAt(p[offset:], int64(offset))
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		offset += n
	}
	return nil
}

func (l *boundedLog) Run(ctx context.Context) {
	t := time.NewTicker(logTrimEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			_ = l.Trim()
		case <-ctx.Done():
			return
		}
	}
}

func appendMode(file *os.File) error {
	flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if flags&unix.O_APPEND != 0 {
		return nil
	}
	_, err = unix.FcntlInt(file.Fd(), unix.F_SETFL, flags|unix.O_APPEND)
	return err
}
