package gitexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func git(t *testing.T, path string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", path}, args...)...)
	cmd.Env = environment()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSuffix(string(out), "\n")
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func initRepo(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, path, "init", "-q", "-b", "main")
	git(t, path, "config", "user.name", "GWM test")
	git(t, path, "config", "user.email", "gwm@example.test")
	git(t, path, "config", "commit.gpgSign", "false")
	git(t, path, "config", "core.hooksPath", filepath.Join(path, "no-hooks"))
	return path
}

func write(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, path, message string) {
	t.Helper()
	git(t, path, "add", "--all")
	git(t, path, "commit", "-q", "-m", message)
}

func mustInspect(t *testing.T, path string) Status {
	t.Helper()
	s, err := Inspect(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInspectStatusLifecycle(t *testing.T) {
	repo := initRepo(t, filepath.Join(tempDir(t), "working repo"))
	s := mustInspect(t, repo)
	if s.Branch != "main" || !s.Unborn || s.Detached || s.Head != "" || s.Name != "working repo" {
		t.Fatalf("unexpected initial status: %+v", s)
	}
	oldName, newName := "old file.txt", "new file.txt"
	if runtime.GOOS != "windows" {
		oldName, newName = "? old\nfile.txt", "new\tfile.txt"
	}
	write(t, filepath.Join(repo, "tracked.txt"), "initial\n")
	write(t, filepath.Join(repo, oldName), "rename content\n")
	commitAll(t, repo, "initial")
	write(t, filepath.Join(repo, "tracked.txt"), "unstaged\n")
	write(t, filepath.Join(repo, "staged.txt"), "staged\n")
	git(t, repo, "add", "staged.txt")
	write(t, filepath.Join(repo, "staged.txt"), "staged then modified\n")
	git(t, repo, "mv", "--", oldName, newName)
	untracked := "a.txt"
	if runtime.GOOS != "windows" {
		untracked = "a\n# branch.head fake.txt"
	}
	write(t, filepath.Join(repo, "untracked", untracked), "a")
	write(t, filepath.Join(repo, "untracked", "b.txt"), "b")
	s = mustInspect(t, repo)
	if s.Unborn || s.Detached || len(s.Head) < 40 || s.Staged != 2 || s.Modified != 2 || s.Untracked != 2 || s.Conflicts != 0 {
		t.Fatalf("unexpected dirty status: %+v", s)
	}
	commitAll(t, repo, "save changes")
	write(t, filepath.Join(repo, "tracked.txt"), "stash me\n")
	git(t, repo, "stash", "push", "-q", "-m", "test")
	s = mustInspect(t, repo)
	if s.Stash != 1 || s.Staged != 0 || s.Modified != 0 || s.Untracked != 0 {
		t.Fatalf("unexpected stash status: %+v", s)
	}
	git(t, repo, "checkout", "-q", "--detach", "HEAD")
	s = mustInspect(t, repo)
	if !s.Detached || s.Branch != "(detached)" || s.Unborn {
		t.Fatalf("unexpected detached status: %+v", s)
	}
}

func TestInspectConflicts(t *testing.T) {
	repo := initRepo(t, tempDir(t))
	write(t, filepath.Join(repo, "conflict.txt"), "initial\n")
	commitAll(t, repo, "initial")
	git(t, repo, "checkout", "-q", "-b", "feature")
	write(t, filepath.Join(repo, "conflict.txt"), "feature\n")
	commitAll(t, repo, "feature")
	git(t, repo, "checkout", "-q", "main")
	write(t, filepath.Join(repo, "conflict.txt"), "main\n")
	commitAll(t, repo, "main")
	cmd := exec.Command("git", "-C", repo, "merge", "feature")
	cmd.Env = environment()
	if err := cmd.Run(); err == nil {
		t.Fatal("expected merge conflict")
	}
	s := mustInspect(t, repo)
	if s.Conflicts != 1 || s.Staged != 0 || s.Modified != 0 {
		t.Fatalf("unexpected conflicted status: %+v", s)
	}
}

func TestFetchUpdatesTrackingWithoutMovingBranch(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	remote := filepath.Join(base, "remote.git")
	git(t, base, "init", "-q", "--bare", "-b", "main", remote)
	local := initRepo(t, filepath.Join(base, "local"))
	write(t, filepath.Join(local, "base.txt"), "base")
	commitAll(t, local, "base")
	git(t, local, "remote", "add", "origin", remote)
	git(t, local, "push", "-q", "-u", "origin", "main")
	peer := initRepo(t, filepath.Join(base, "peer"))
	git(t, peer, "remote", "add", "origin", remote)
	git(t, peer, "fetch", "-q", "origin")
	git(t, peer, "reset", "-q", "--hard", "origin/main")
	write(t, filepath.Join(peer, "remote.txt"), "remote")
	commitAll(t, peer, "remote")
	git(t, peer, "push", "-q", "origin", "main")
	write(t, filepath.Join(local, "local.txt"), "local")
	commitAll(t, local, "local")
	before := git(t, local, "rev-parse", "HEAD")
	if err := Fetch(ctx, local); err != nil {
		t.Fatal(err)
	}
	s := mustInspect(t, local)
	if s.Upstream != "origin/main" || s.Ahead != 1 || s.Behind != 1 {
		t.Fatalf("unexpected tracking status: %+v", s)
	}
	if after := git(t, local, "rev-parse", "HEAD"); before != after {
		t.Fatalf("fetch moved branch: %s -> %s", before, after)
	}
	git(t, local, "update-ref", "-d", "refs/remotes/origin/main")
	s = mustInspect(t, local)
	if !s.UpstreamGone || s.Upstream != "origin/main" {
		t.Fatalf("missing upstream tracking ref should be unavailable: %+v", s)
	}
}

func TestRootValidationAndEnvironmentIsolation(t *testing.T) {
	base := tempDir(t)
	name := "repo with spaces"
	if runtime.GOOS != "windows" {
		name += "\n"
	}
	repo := initRepo(t, filepath.Join(base, name))
	other := initRepo(t, filepath.Join(base, "other"))
	write(t, filepath.Join(repo, "ours.txt"), "ours")
	write(t, filepath.Join(other, "theirs.txt"), "theirs")
	git(t, other, "add", "--all")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	s := mustInspect(t, repo)
	if s.Staged != 0 || s.Untracked != 1 || s.Path != repo {
		t.Fatalf("Git environment redirected inspection: %+v", s)
	}
	subdir := filepath.Join(repo, "nested")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if root, err := Root(context.Background(), subdir); err != nil || root != repo {
		t.Fatalf("nested path root: got %q, %v", root, err)
	}
	if _, err := Root(context.Background(), base); err == nil {
		t.Fatal("accepted non-repository")
	}
	if _, err := Root(context.Background(), filepath.Join(repo, ".git")); err == nil {
		t.Fatal("accepted Git metadata as a worktree")
	}
	if _, err := Root(context.Background(), filepath.Join(repo, "ours.txt")); err == nil {
		t.Fatal("accepted regular file")
	}
	bare := filepath.Join(base, "bare.git")
	git(t, base, "init", "-q", "--bare", bare)
	if _, err := Root(context.Background(), bare); err == nil {
		t.Fatal("accepted bare repository")
	}
}

func TestFailureAndCancellation(t *testing.T) {
	repo := initRepo(t, tempDir(t))
	git(t, repo, "remote", "add", "origin", filepath.Join(tempDir(t), "missing.git"))
	if err := Fetch(context.Background(), repo); err == nil {
		t.Fatal("fetch from missing remote succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Inspect(ctx, repo); !errors.Is(err, context.Canceled) {
		t.Fatalf("inspect cancellation: %v", err)
	}
	if _, err := Discover(ctx, repo, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan cancellation: %v", err)
	}
}

func TestLimitedErrorsDrainInput(t *testing.T) {
	b := limitedBuffer{limit: 4}
	if n, err := b.Write([]byte("abcdefgh")); err != nil || n != 8 || b.String() != "abcd" {
		t.Fatalf("unexpected bounded write: n=%d err=%v text=%q", n, err, b.String())
	}
	if n, err := b.Write([]byte("more")); err != nil || n != 4 || b.String() != "abcd" {
		t.Fatalf("unexpected overflow write: n=%d err=%v text=%q", n, err, b.String())
	}
}

func TestDiscoverDepthExclusionsAndLinkedWorktrees(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	a := initRepo(t, filepath.Join(base, "a"))
	write(t, filepath.Join(a, "file.txt"), "base")
	commitAll(t, a, "base")
	b := initRepo(t, filepath.Join(base, "group", "b"))
	initRepo(t, filepath.Join(base, "group", "deep", "c"))
	initRepo(t, filepath.Join(base, "node_modules", "ignored"))
	tree := filepath.Join(base, "linked tree")
	if err := AddWorktree(ctx, a, tree, "feature", true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(a, filepath.Join(base, "alias")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(base, filepath.Join(base, "loop")); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{a, b, tree}
	got, err := Discover(ctx, base, 2)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("depth-two scan: got %v, %v; want %v", got, err, want)
	}
	got, err = Discover(ctx, base, 1)
	if err != nil || !reflect.DeepEqual(got, []string{a, tree}) {
		t.Fatalf("depth-one scan: got %v, %v", got, err)
	}
	got, err = Discover(ctx, a, 0)
	if err != nil || !reflect.DeepEqual(got, []string{a}) {
		t.Fatalf("depth-zero scan: got %v, %v", got, err)
	}
	if _, err := Discover(ctx, base, -1); err == nil {
		t.Fatal("negative depth accepted")
	}
	if _, err := Discover(ctx, filepath.Join(a, "file.txt"), 1); err == nil {
		t.Fatal("regular file accepted as scan root")
	}
}
