package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Env is the environment for an agent's process, without what would make it
// believe it runs inside the agent that started Midwatch.
func Env() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CLAUDECODE=") || strings.HasPrefix(kv, "CLAUDE_CODE_") || strings.HasPrefix(kv, "T3CODE_THREAD_ID=") || strings.HasPrefix(kv, "MIDWATCH_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// run runs a program and returns what it printed; its error carries what the
// program said about it.
func run(ctx context.Context, dir, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, Env()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("%s is not installed", name)
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s %s: %w", name, args[0], ctx.Err())
		}
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if len(msg) > 600 {
			msg = msg[:600] + "…"
		}
		return out.String(), fmt.Errorf("%s %s: %w: %s", name, args[0], err, msg)
	}
	return out.String(), nil
}
