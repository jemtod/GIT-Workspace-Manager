package gitexec

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorktreeLifecycleAndProtections(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	repo := initRepo(t, filepath.Join(base, "main"))
	write(t, filepath.Join(repo, "tracked.txt"), "base")
	commitAll(t, repo, "base")
	name := "feature tree"
	if runtime.GOOS != "windows" {
		name += "\nwith newline"
	}
	linked := filepath.Join(base, name)
	if err := AddWorktree(ctx, repo, linked, "feature", true); err != nil {
		t.Fatal(err)
	}
	trees, err := Worktrees(ctx, repo)
	if err != nil || len(trees) != 2 {
		t.Fatalf("worktree list: %v, %v", trees, err)
	}
	if trees[0].Path != repo || trees[0].Branch != "main" || trees[1].Path != linked || trees[1].Branch != "feature" {
		t.Fatalf("incorrect worktree metadata: %+v", trees)
	}
	if s := mustInspect(t, linked); s.Path != linked || s.Branch != "feature" || s.Detached {
		t.Fatalf("linked worktree status: %+v", s)
	}
	write(t, filepath.Join(linked, "new file.txt"), "untracked data")
	if err := RemoveWorktree(ctx, repo, linked); err == nil {
		t.Fatal("removed dirty worktree")
	}
	if _, err := os.Stat(filepath.Join(linked, "new file.txt")); err != nil {
		t.Fatalf("dirty worktree data lost: %v", err)
	}
	if err := os.Remove(filepath.Join(linked, "new file.txt")); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "worktree", "lock", "--reason", "test lock", linked)
	trees, err = Worktrees(ctx, linked)
	if err != nil || !trees[1].Locked {
		t.Fatalf("lock metadata: %+v, %v", trees, err)
	}
	if err := RemoveWorktree(ctx, repo, linked); err == nil {
		t.Fatal("removed locked worktree")
	}
	git(t, repo, "worktree", "unlock", linked)
	if err := RemoveWorktree(ctx, repo, repo); err == nil {
		t.Fatal("removed main worktree")
	}
	if err := RemoveWorktree(ctx, repo, base); err == nil {
		t.Fatal("accepted unrelated directory for removal")
	}
	if err := RemoveWorktree(ctx, repo, linked); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linked); !os.IsNotExist(err) {
		t.Fatalf("clean worktree directory still exists: %v", err)
	}
	git(t, repo, "show-ref", "--verify", "refs/heads/feature")
	git(t, repo, "branch", "existing")
	existing := filepath.Join(base, "existing tree")
	if err := AddWorktree(ctx, repo, existing, "existing", false); err != nil {
		t.Fatal(err)
	}
	if err := AddWorktree(ctx, repo, filepath.Join(base, "bad"), "--orphan", false); err == nil {
		t.Fatal("accepted option-like branch")
	}
	if err := AddWorktree(ctx, repo, filepath.Join(base, "invalid"), "bad branch", true); err == nil {
		t.Fatal("accepted invalid branch")
	}
	if err := AddWorktree(ctx, repo, "", "valid", true); err == nil {
		t.Fatal("accepted empty destination")
	}
}

func TestDetachedAndPrunableWorktreeMetadata(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	repo := initRepo(t, filepath.Join(base, "main"))
	write(t, filepath.Join(repo, "tracked.txt"), "base")
	commitAll(t, repo, "base")
	linked := filepath.Join(base, "detached")
	git(t, repo, "worktree", "add", "-q", "--detach", linked, "HEAD")
	trees, err := Worktrees(ctx, repo)
	if err != nil || len(trees) != 2 || !trees[1].Detached || trees[1].Branch != "" {
		t.Fatalf("detached worktree metadata: %+v, %v", trees, err)
	}
	if err := os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	trees, err = Worktrees(ctx, repo)
	if err != nil || len(trees) != 2 || !trees[1].Prunable {
		t.Fatalf("prunable worktree metadata: %+v, %v", trees, err)
	}
}

func TestIgnoredFilesProtectWorktreeFromRemoval(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	repo := initRepo(t, filepath.Join(base, "main"))
	write(t, filepath.Join(repo, ".gitignore"), ".env\nignored-cache/\n")
	commitAll(t, repo, "ignore local data")
	linked := filepath.Join(base, "linked")
	if err := AddWorktree(ctx, repo, linked, "feature", true); err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{".env", filepath.Join("ignored-cache", "unique-data.txt")} {
		path := filepath.Join(linked, relative)
		write(t, path, "unique local data")
		if err := RemoveWorktree(ctx, repo, linked); err == nil || !strings.Contains(err.Error(), "ignored files") {
			t.Fatalf("ignored file %q did not prevent removal: %v", relative, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "unique local data" {
			t.Fatalf("ignored data was changed or removed: %q, %v", data, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(linked, "ignored-cache")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWorktree(ctx, repo, linked); err != nil {
		t.Fatalf("clean worktree cannot be removed after ignored data was moved: %v", err)
	}
}

func TestMissingWorktreeRemovalRefusesWithoutCleanup(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	repo := initRepo(t, filepath.Join(base, "main"))
	write(t, filepath.Join(repo, "tracked.txt"), "base")
	commitAll(t, repo, "base")
	linked := filepath.Join(base, "missing")
	if err := AddWorktree(ctx, repo, linked, "feature", true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWorktree(ctx, repo, linked); err == nil {
		t.Fatal("missing worktree removal unexpectedly succeeded")
	}
	trees, err := Worktrees(ctx, repo)
	if err != nil || len(trees) != 2 || trees[1].Path != linked {
		t.Fatalf("failed removal changed worktree metadata: %+v, %v", trees, err)
	}
}

func TestHiddenTrackedChangesProtectWorktreeFromRemoval(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			ctx := context.Background()
			base := tempDir(t)
			repo := initRepo(t, filepath.Join(base, "main"))
			write(t, filepath.Join(repo, "config.txt"), "committed\n")
			commitAll(t, repo, "base")
			linked := filepath.Join(base, "linked")
			if err := AddWorktree(ctx, repo, linked, "feature", true); err != nil {
				t.Fatal(err)
			}
			git(t, linked, "update-index", "--"+flag, "config.txt")
			write(t, filepath.Join(linked, "config.txt"), "unique local edits\n")
			if err := RemoveWorktree(ctx, repo, linked); err == nil || !strings.Contains(err.Error(), "index flags") {
				t.Fatalf("%s did not prevent worktree removal: %v", flag, err)
			}
			data, err := os.ReadFile(filepath.Join(linked, "config.txt"))
			if err != nil || string(data) != "unique local edits\n" {
				t.Fatalf("hidden tracked edits were lost: %q, %v", data, err)
			}
			git(t, linked, "update-index", "--no-"+flag, "config.txt")
			if err := RemoveWorktree(ctx, repo, linked); err == nil {
				t.Fatal("clearing flags allowed removal of modified tracked file")
			}
			git(t, linked, "checkout", "--", "config.txt")
			if err := RemoveWorktree(ctx, repo, linked); err != nil {
				t.Fatalf("clean worktree with cleared flags cannot be removed: %v", err)
			}
		})
	}
}
