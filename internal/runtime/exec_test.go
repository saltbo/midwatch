package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDropWorktree(t *testing.T) {
	ctx := t.Context()
	repo, tree := t.TempDir(), filepath.Join(t.TempDir(), "tree")
	git := func(args ...string) string {
		t.Helper()
		out, err := run(ctx, repo, "", "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "first")
	git("worktree", "add", "-q", "-b", "work", tree)
	if err := os.WriteFile(filepath.Join(tree, "left"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second finds it gone
		if err := dropWorktree(ctx, tree, "work"); err != nil {
			t.Fatal(err)
		}
	}
	if out := git("worktree", "list") + git("branch"); strings.Contains(out, "work\n") || strings.Contains(out, tree) {
		t.Fatalf("left behind: %s", out)
	}
	git("worktree", "add", "-q", "--detach", tree)
	if err := dropWorktree(ctx, tree, "work"); err != nil {
		t.Fatalf("a branch that was removed already: %v", err)
	}
	if err := dropWorktree(ctx, repo, ""); err == nil {
		t.Fatal("removed the main checkout")
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
}
