package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// CanAsk are the providers Ask knows.
var CanAsk = []string{"claude", "codex"}

// Ask puts one question to a model, which has no tools and remembers nothing.
// It goes to the provider's own program, because a question asked many times a
// day would bury a person's list of conversations.
func Ask(ctx context.Context, m store.Model, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "midwatch-ask-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	switch m.Provider {
	case "claude":
		args := []string{"-p", "--model", m.Model, "--tools", "", "--no-session-persistence", "--setting-sources", ""}
		if m.Effort != "" {
			args = append(args, "--effort", m.Effort)
		}
		return run(ctx, dir, prompt, "claude", args...)
	case "codex":
		file := filepath.Join(dir, "answer")
		args := []string{"exec", "--ephemeral", "-s", "read-only", "--skip-git-repo-check", "-m", m.Model, "-o", file}
		if m.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+m.Effort)
		}
		if _, err := run(ctx, dir, prompt, "codex", append(args, "-")...); err != nil {
			return "", err
		}
		b, err := os.ReadFile(file)
		return string(b), err
	}
	return "", fmt.Errorf("the secretary runs on claude or codex, and not on %q", m.Provider)
}
