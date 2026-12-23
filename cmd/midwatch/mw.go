package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/internal/toolbox"
)

// mw is the tool of captains and crews, whom MIDWATCH_TOKEN names, and of
// their owner. The core answers, except for a fleet's own commands: those run
// here, where the caller is, with its rights and not the core's.
func mw(ctx context.Context, dir home.Dir, argv []string, in io.Reader, out io.Writer) error {
	c, err := api.Dial(dir, os.Getenv("MIDWATCH_TOKEN"))
	if err != nil {
		return err
	}
	defer c.Close()
	run := api.Run{Argv: argv}
	if len(argv) > 1 && argv[0] == "--fleet" {
		run.Fleet, run.Argv = argv[1], argv[2:]
	}
	if run.Dir, err = os.Getwd(); err != nil {
		return err
	}
	if run.Stdin, err = piped(in); err != nil {
		return err
	}
	var r engine.Reply
	if err := c.Call(ctx, "mw", run, &r); err != nil {
		return err
	}
	if r.Tools == nil {
		_, err = fmt.Fprintln(out, strings.TrimSpace(r.Text))
		return err
	}
	return runTool(ctx, c, run, r.Tools, out)
}

// piped reads the standard input when something is put into it. An agent's
// shell often leaves it open with nothing to come, so only a file or a pipe
// that speaks up soon is read.
func piped(in io.Reader) (string, error) {
	f, ok := in.(*os.File)
	if ok {
		st, err := f.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return "", nil
		}
		if !st.Mode().IsRegular() {
			first := make(chan struct{})
			var head [1]byte
			var n int
			var rerr error
			go func() { n, rerr = f.Read(head[:]); close(first) }()
			select {
			case <-first:
			case <-time.After(time.Second):
				return "", nil
			}
			if rerr != nil {
				return "", nil // it ended with nothing in it
			}
			rest, err := io.ReadAll(f)
			return string(head[:n]) + string(rest), err
		}
	}
	b, err := io.ReadAll(in)
	return string(b), err
}

func runTool(ctx context.Context, c *api.Client, run api.Run, t *engine.Tools, out io.Writer) error {
	load, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	box, err := toolbox.Load(load, t.Files, nil)
	if err != nil {
		return err
	}
	cmd, rest, ok := box.Find(run.Argv)
	if !ok {
		return fmt.Errorf("there is no `mw %s`; see `mw help`", strings.Join(run.Argv[:min(2, len(run.Argv))], " "))
	}
	args, err := cmd.Parse(rest)
	if err != nil {
		return err
	}
	began := time.Now()
	text, err := box.Run(ctx, cmd, args, run.Dir, func(op string, a json.RawMessage) (json.RawMessage, error) {
		var res json.RawMessage
		return res, c.Call(ctx, "tool", api.ToolCall{Fleet: run.Fleet, Op: op, Args: a, Dir: run.Dir}, &res)
	})
	ran := api.Ran{Fleet: run.Fleet, ToolRun: store.ToolRun{Command: cmd.Name, Version: t.Version, Args: strings.Join(rest, " "), MS: time.Since(began).Milliseconds()}}
	if err != nil {
		ran.Error = err.Error()
	}
	if rerr := c.Call(context.WithoutCancel(ctx), "ran", ran, nil); rerr != nil && err == nil {
		fmt.Fprintln(os.Stderr, "midwatch: the use was not recorded:", rerr)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, text)
	return err
}
