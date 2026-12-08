package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jemtod/GIT-Workspace-Manager/internal/app"
	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
)

type invocation struct {
	code   int
	stdout string
	stderr string
}

type cli struct {
	t      *testing.T
	config string
}

func newCLI(t *testing.T) cli {
	t.Helper()
	return cli{t: t, config: filepath.Join(t.TempDir(), "settings", "registry.json")}
}

func (c cli) run(args ...string) invocation {
	c.t.Helper()
	var stdout, stderr bytes.Buffer
	code := app.Run(context.Background(), append([]string{"--config", c.config}, args...), nil, &stdout, &stderr, "test-version")
	return invocation{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (c cli) success(args ...string) invocation {
	c.t.Helper()
	r := c.run(args...)
	if r.code != 0 || r.stderr != "" {
		c.t.Fatalf("gwm %q failed (code %d):\nstdout: %s\nstderr: %s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func (c cli) failure(args ...string) invocation {
	c.t.Helper()
	r := c.run(args...)
	if r.code == 0 || r.stderr == "" {
		c.t.Fatalf("gwm %q should fail: %#v", args, r)
	}
	return r
}

func decode[T any](t *testing.T, output string) T {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(output))
	var value T
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("invalid JSON output %q: %v", output, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("unexpected data after JSON: %q, error %v", output, err)
	}
	return value
}

func git(t *testing.T, path string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", path}, args...)...)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %q %q: %v\n%s", path, args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func initRepo(t *testing.T, path string, commit bool) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	git(t, path, "init", "--quiet", "--template=", "--initial-branch=main")
	git(t, path, "config", "user.name", "Workspace tests")
	git(t, path, "config", "user.email", "workspace@example.test")
	git(t, path, "config", "commit.gpgsign", "false")
	git(t, path, "config", "core.hooksPath", filepath.Join(path, "no-hooks"))
	git(t, path, "config", "core.autocrlf", "false")
	if commit {
		writeFile(t, filepath.Join(path, "tracked.txt"), "initial\n")
		commitAll(t, path, "initial")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func commitAll(t *testing.T, path, message string) {
	t.Helper()
	git(t, path, "add", "--all")
	git(t, path, "commit", "--quiet", "-m", message)
}

func TestEmptyRegistryAndNonTTYDefault(t *testing.T) {
	c := newCLI(t)
	output := c.success("list", "--json").stdout
	if strings.TrimSpace(output) != "[]" {
		t.Fatalf("empty list output = %q, want []", output)
	}
	if paths := decode[[]string](t, output); paths == nil || len(paths) != 0 {
		t.Fatalf("empty list was not an empty JSON array: %#v", paths)
	}
	if output := c.success("status", "--json").stdout; strings.TrimSpace(output) != "[]" {
		t.Fatalf("empty status output = %q", output)
	}
	if r := c.success(); !strings.Contains(r.stdout, "No registered repositories") {
		t.Fatalf("default non-TTY invocation did not show status: %q", r.stdout)
	}
	if _, err := os.Stat(filepath.Dir(c.config)); !os.IsNotExist(err) {
		t.Fatalf("read-only commands created config directory: %v", err)
	}
}

func TestScanIsReadOnlyAndRecursiveAddDeduplicates(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	one := initRepo(t, filepath.Join(root, "one"), true)
	two := initRepo(t, filepath.Join(root, "nested", "two"), true)
	initRepo(t, filepath.Join(root, "node_modules", "ignored"), true)
	shallow := decode[[]string](t, c.success("scan", root, "--depth", "1", "--json").stdout)
	if !slices.Equal(shallow, []string{one}) {
		t.Fatalf("shallow scan = %v, want %s", shallow, one)
	}
	deep := decode[[]string](t, c.success("scan", root, "--depth=2", "--json").stdout)
	want := []string{one, two}
	slices.Sort(want)
	if !slices.Equal(deep, want) {
		t.Fatalf("recursive scan = %v, want %v", deep, want)
	}
	if _, err := os.Stat(c.config); !os.IsNotExist(err) {
		t.Fatalf("scan wrote registry: %v", err)
	}
	c.success("add", root, "--recursive", "--depth", "2")
	subdir := filepath.Join(one, "source", "nested")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	c.success("add", one, subdir)
	listed := decode[[]string](t, c.success("list", "--json").stdout)
	if !slices.Equal(listed, want) {
		t.Fatalf("registered paths = %v, want %v", listed, want)
	}
	before, err := os.ReadFile(c.config)
	if err != nil {
		t.Fatal(err)
	}
	c.success("scan", root, "--json")
	after, err := os.ReadFile(c.config)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("scan changed existing registry")
	}
}

func TestStatusJSONAndFilters(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	clean := initRepo(t, filepath.Join(root, "alpha"), true)
	changed := initRepo(t, filepath.Join(root, "Zulu"), true)
	newRepo := initRepo(t, filepath.Join(root, "new repo"), false)
	git(t, clean, "checkout", "--quiet", "-b", "feature/database")
	writeFile(t, filepath.Join(changed, "tracked.txt"), "modified\n")
	writeFile(t, filepath.Join(changed, "staged.txt"), "staged\n")
	git(t, changed, "add", "staged.txt")
	writeFile(t, filepath.Join(changed, "untracked.txt"), "untracked\n")
	c.success("add", changed, newRepo, clean)
	statuses := decode[[]gitexec.Status](t, c.success("status", "--json").stdout)
	if len(statuses) != 3 || statuses[0].Path != clean || statuses[1].Path != newRepo || statuses[2].Path != changed {
		t.Fatalf("default name sort = %+v", statuses)
	}
	if s := statuses[1]; !s.Unborn || s.Branch != "main" || s.Head != "" {
		t.Fatalf("new repository state = %+v", s)
	}
	if s := statuses[2]; s.Staged != 1 || s.Modified != 1 || s.Untracked != 1 || s.Error != "" {
		t.Fatalf("dirty repository state = %+v", s)
	}
	dirty := decode[[]gitexec.Status](t, c.success("status", "--dirty", "--json").stdout)
	if len(dirty) != 1 || dirty[0].Path != changed {
		t.Fatalf("dirty filter = %+v", dirty)
	}
	filtered := decode[[]gitexec.Status](t, c.success("status", "--filter", "DATABASE", "--json").stdout)
	if len(filtered) != 1 || filtered[0].Path != clean {
		t.Fatalf("branch filter = %+v", filtered)
	}
	filtered = decode[[]gitexec.Status](t, c.success("status", "--filter", "zULu", "--json").stdout)
	if len(filtered) != 1 || filtered[0].Path != changed {
		t.Fatalf("case-insensitive name filter = %+v", filtered)
	}
	if output := c.success("status", "--filter", "not-found", "--json").stdout; strings.TrimSpace(output) != "[]" {
		t.Fatalf("empty filter output = %q", output)
	}
	byState := decode[[]gitexec.Status](t, c.success("status", "--sort", "state", "--json").stdout)
	if byState[0].Path != changed {
		t.Fatalf("state sort does not put changed before clean: %+v", byState)
	}
	byPath := decode[[]gitexec.Status](t, c.success("status", "--sort", "path", "--json").stdout)
	paths := make([]string, len(byPath))
	for i := range byPath {
		paths[i] = byPath[i].Path
	}
	if !slices.IsSorted(paths) {
		t.Fatalf("path sort = %v", paths)
	}
	selected := decode[[]gitexec.Status](t, c.success("status", "Zulu", changed, "--json").stdout)
	if len(selected) != 1 || selected[0].Path != changed {
		t.Fatalf("duplicate selectors should inspect one repository: %+v", selected)
	}
	if table := c.success("status", changed).stdout; !strings.Contains(table, "S:1 M:1 ?:1 !:0") {
		t.Fatalf("plain table missing change counters: %s", table)
	}
}

func TestAmbiguousNameNeedsFullPath(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	one := initRepo(t, filepath.Join(root, "a", "shared-name"), true)
	two := initRepo(t, filepath.Join(root, "b", "shared-name"), true)
	c.success("add", one, two)
	r := c.failure("status", "shared-name", "--json")
	if !strings.Contains(r.stderr, "ambiguous") || !strings.Contains(r.stderr, "full path") {
		t.Fatalf("ambiguity error lacks resolution: %q", r.stderr)
	}
	statuses := decode[[]gitexec.Status](t, c.success("status", one, "--json").stdout)
	if len(statuses) != 1 || statuses[0].Path != one {
		t.Fatalf("full-path selection = %+v", statuses)
	}
	c.failure("remove", "shared-name")
	if got := decode[[]string](t, c.success("list", "--json").stdout); len(got) != 2 {
		t.Fatalf("ambiguous remove changed registry: %v", got)
	}
}

func TestRemoveKeepsFilesAndCanForgetDeletedRepository(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	kept := initRepo(t, filepath.Join(root, "keep-files"), true)
	deleted := initRepo(t, filepath.Join(root, "deleted"), true)
	c.success("add", kept, deleted)
	c.success("remove", "keep-files")
	if contents, err := os.ReadFile(filepath.Join(kept, "tracked.txt")); err != nil || string(contents) != "initial\n" {
		t.Fatalf("unregister removed or changed repository files: %q, %v", contents, err)
	}
	if err := os.RemoveAll(deleted); err != nil {
		t.Fatal(err)
	}
	r := c.failure("status", "--json")
	statuses := decode[[]gitexec.Status](t, r.stdout)
	if len(statuses) != 1 || statuses[0].Path != deleted || statuses[0].Error == "" {
		t.Fatalf("deleted repository not reported in JSON: %+v", statuses)
	}
	c.success("remove", deleted)
	if output := c.success("list", "--json").stdout; strings.TrimSpace(output) != "[]" {
		t.Fatalf("deleted repository remains registered: %q", output)
	}
}

func TestRegisteredDirectoryWithoutGitMetadataCanBeReportedAndUnregistered(t *testing.T) {
	c := newCLI(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "metadata-removed"), true)
	c.success("add", repo)
	if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"metadata-removed", repo} {
		r := c.failure("status", selector, "--json")
		if r.code != 1 {
			t.Fatalf("unavailable registered repository exit code = %d, want 1", r.code)
		}
		statuses := decode[[]gitexec.Status](t, r.stdout)
		if len(statuses) != 1 || statuses[0].Path != repo || statuses[0].Name != "metadata-removed" || statuses[0].Error == "" {
			t.Fatalf("registered repository failure should remain a JSON row: %+v", statuses)
		}
	}
	c.success("remove", "metadata-removed")
	if got := c.success("list", "--json").stdout; strings.TrimSpace(got) != "[]" {
		t.Fatalf("repository without metadata remains registered: %q", got)
	}
	if contents, err := os.ReadFile(filepath.Join(repo, "tracked.txt")); err != nil || string(contents) != "initial\n" {
		t.Fatalf("unregister changed remaining files: %q, %v", contents, err)
	}
}

func TestNestedRepositoryLosingMetadataDoesNotBecomeItsParent(t *testing.T) {
	c := newCLI(t)
	parent := initRepo(t, filepath.Join(t.TempDir(), "parent-repo"), true)
	child := initRepo(t, filepath.Join(parent, "child-repo"), true)
	c.success("add", parent, child)
	if err := os.RemoveAll(filepath.Join(child, ".git")); err != nil {
		t.Fatal(err)
	}
	r := c.failure("status", "--json")
	if r.code != 1 {
		t.Fatalf("nested unavailable repository exit code = %d, want 1", r.code)
	}
	statuses := decode[[]gitexec.Status](t, r.stdout)
	if len(statuses) != 2 {
		t.Fatalf("status omitted registered repository: %+v", statuses)
	}
	byPath := make(map[string]gitexec.Status)
	for _, status := range statuses {
		if _, duplicate := byPath[status.Path]; duplicate {
			t.Fatalf("child repository was substituted by parent: %+v", statuses)
		}
		byPath[status.Path] = status
	}
	if s, ok := byPath[parent]; !ok || s.Error != "" || s.Name != "parent-repo" {
		t.Fatalf("parent should remain inspectable: %+v", statuses)
	}
	if s, ok := byPath[child]; !ok || s.Error == "" || s.Name != "child-repo" {
		t.Fatalf("child error lost its registered identity: %+v", statuses)
	}
	c.failure("fetch", "child-repo")
	c.failure("worktree", "list", "child-repo", "--json")
	c.success("remove", "child-repo")
	if paths := decode[[]string](t, c.success("list", "--json").stdout); !slices.Equal(paths, []string{parent}) {
		t.Fatalf("removing unavailable child changed parent registration: %v", paths)
	}
	if contents, err := os.ReadFile(filepath.Join(child, "tracked.txt")); err != nil || string(contents) != "initial\n" {
		t.Fatalf("unregister changed child files: %q, %v", contents, err)
	}
}

func TestRemoveUnregisteredPathDoesNotCreateRegistry(t *testing.T) {
	c := newCLI(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "not-registered"), true)
	c.failure("remove", repo)
	if _, err := os.Stat(c.config); !os.IsNotExist(err) {
		t.Fatalf("removing an unregistered path wrote an empty registry: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(c.config)); !os.IsNotExist(err) {
		t.Fatalf("removing an unregistered path created registry directory: %v", err)
	}
	if contents, err := os.ReadFile(filepath.Join(repo, "tracked.txt")); err != nil || string(contents) != "initial\n" {
		t.Fatalf("unregistered repository files changed: %q, %v", contents, err)
	}
}

func TestCorruptRegistryIsReportedAndPreserved(t *testing.T) {
	c := newCLI(t)
	const broken = `{"version":1,"repositories":[`
	writeFile(t, c.config, broken)
	for _, command := range [][]string{{"list", "--json"}, {"status", "--json"}, {"fetch", "--all", "--json"}} {
		r := c.failure(command...)
		if !strings.Contains(r.stderr, "config") {
			t.Fatalf("config error not identified: %q", r.stderr)
		}
	}
	contents, err := os.ReadFile(c.config)
	if err != nil || string(contents) != broken {
		t.Fatalf("corrupt registry was overwritten: %q, %v", contents, err)
	}
}

func TestFetchAllUpdatesTrackingWithoutMerging(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	git(t, root, "init", "--quiet", "--bare", "--template=", "--initial-branch=main", remote)
	producer := initRepo(t, filepath.Join(root, "producer"), true)
	git(t, producer, "remote", "add", "origin", remote)
	git(t, producer, "push", "--quiet", "--set-upstream", "origin", "main")
	consumer := filepath.Join(root, "consumer")
	git(t, root, "clone", "--quiet", remote, consumer)
	consumer, err := filepath.EvalSymlinks(consumer)
	if err != nil {
		t.Fatal(err)
	}
	before := git(t, consumer, "rev-parse", "HEAD")
	beforeContents, err := os.ReadFile(filepath.Join(consumer, "tracked.txt"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(producer, "tracked.txt"), "remote update\n")
	commitAll(t, producer, "remote update")
	git(t, producer, "push", "--quiet")
	c.success("add", consumer)
	stale := decode[[]gitexec.Status](t, c.success("status", "--json").stdout)
	if stale[0].Behind != 0 {
		t.Fatalf("status unexpectedly fetched remote: %+v", stale[0])
	}
	if got := git(t, consumer, "rev-parse", "refs/remotes/origin/main"); got != before {
		t.Fatalf("read-only status updated tracking ref: %s, want %s", got, before)
	}
	type fetchResult struct {
		Path  string `json:"path"`
		Error string `json:"error"`
	}
	results := decode[[]fetchResult](t, c.success("fetch", "--all", "--json").stdout)
	if len(results) != 1 || results[0].Path != consumer || results[0].Error != "" {
		t.Fatalf("fetch results = %+v", results)
	}
	after := decode[[]gitexec.Status](t, c.success("status", "--json").stdout)
	if after[0].Behind != 1 || after[0].Ahead != 0 {
		t.Fatalf("tracking status not updated: %+v", after[0])
	}
	if head := git(t, consumer, "rev-parse", "HEAD"); head != before {
		t.Fatalf("fetch moved working HEAD: %s, want %s", head, before)
	}
	if contents, err := os.ReadFile(filepath.Join(consumer, "tracked.txt")); err != nil || !bytes.Equal(contents, beforeContents) {
		t.Fatalf("fetch changed checked-out file: %q, %v", contents, err)
	}
	git(t, consumer, "remote", "set-url", "origin", filepath.Join(root, "missing-remote.git"))
	r := c.failure("fetch", "--all", "--json")
	results = decode[[]fetchResult](t, r.stdout)
	if len(results) != 1 || results[0].Path != consumer || results[0].Error == "" {
		t.Fatalf("fetch failure not reported per repository: %+v", results)
	}
	if head := git(t, consumer, "rev-parse", "HEAD"); head != before {
		t.Fatal("failed fetch changed HEAD")
	}
}

func TestWorktreeLifecycleAndDirtyProtection(t *testing.T) {
	c := newCLI(t)
	root := t.TempDir()
	repo := initRepo(t, filepath.Join(root, "main-repo"), true)
	linked := filepath.Join(root, "fix worktree")
	c.success("add", repo)
	c.success("worktree", "add", "main-repo", linked, "fix/testing", "--new", "--register")
	linked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}
	worktrees := decode[[]gitexec.Worktree](t, c.success("worktree", "list", repo, "--json").stdout)
	if len(worktrees) != 2 {
		t.Fatalf("worktree list = %+v", worktrees)
	}
	found := false
	for _, wt := range worktrees {
		if wt.Path == linked && wt.Branch == "fix/testing" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new branch/worktree missing: %+v", worktrees)
	}
	listed := decode[[]string](t, c.success("list", "--json").stdout)
	if len(listed) != 2 || !slices.Contains(listed, linked) {
		t.Fatalf("--register did not register worktree: %v", listed)
	}
	statuses := decode[[]gitexec.Status](t, c.success("status", "fix worktree", "--json").stdout)
	if len(statuses) != 1 || statuses[0].Branch != "fix/testing" {
		t.Fatalf("linked worktree status = %+v", statuses)
	}
	writeFile(t, filepath.Join(linked, "untracked.txt"), "keep this\n")
	c.failure("worktree", "remove", repo, linked)
	if contents, err := os.ReadFile(filepath.Join(linked, "untracked.txt")); err != nil || string(contents) != "keep this\n" {
		t.Fatalf("dirty worktree removal lost files: %q, %v", contents, err)
	}
	if err := os.Remove(filepath.Join(linked, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	c.success("worktree", "remove", repo, linked)
	if _, err := os.Stat(linked); !os.IsNotExist(err) {
		t.Fatalf("clean worktree still exists after removal: %v", err)
	}
	listed = decode[[]string](t, c.success("list", "--json").stdout)
	if !slices.Equal(listed, []string{repo}) {
		t.Fatalf("removed worktree remains in registry: %v", listed)
	}
	if got := git(t, repo, "branch", "--list", "fix/testing"); got != "fix/testing" {
		t.Fatalf("worktree removal deleted branch: %q", got)
	}
	c.failure("worktree", "remove", repo, repo)
	if _, err := os.Stat(filepath.Join(repo, "tracked.txt")); err != nil {
		t.Fatalf("main worktree protection failed: %v", err)
	}
}

func TestInvalidCommandsOptionsAndArity(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{
		{"unknown-command"},
		{"--unknown-global"},
		{"--jobs", "0", "list"},
		{"--jobs", "65", "list"},
		{"--timeout", "0s", "list"},
		{"add"},
		{"add", "--depth", "-1", "."},
		{"add", ".", "--bogus"},
		{"remove"},
		{"scan", "a", "b"},
		{"scan", "--depth", "-1"},
		{"scan", "--depth"},
		{"list", "extra"},
		{"status", "--sort", "wrong"},
		{"status", "--unknown"},
		{"fetch"},
		{"fetch", "one", "two"},
		{"fetch", "--all", "extra"},
		{"dashboard", "extra"},
		{"worktree", "other"},
		{"worktree", "list"},
		{"worktree", "list", "one", "two"},
		{"worktree", "add", "one", "two"},
		{"worktree", "remove", "one"},
		{"worktree", "list", "one", "--new"},
		{"worktree", "remove", "one", "two", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := c.run(args...)
			if r.code == 0 || r.stderr == "" {
				t.Fatalf("invalid invocation accepted: %q => %+v", args, r)
			}
		})
	}
	if _, err := os.Stat(c.config); !os.IsNotExist(err) {
		t.Fatalf("invalid command created registry: %v", err)
	}
}

func TestHelpVersionAndDashboardTerminalRequirement(t *testing.T) {
	c := newCLI(t)
	for _, args := range [][]string{{"version"}, {"--version"}} {
		if got := c.success(args...).stdout; got != "gwm test-version\n" {
			t.Fatalf("version output = %q", got)
		}
	}
	for _, args := range [][]string{
		{"help"}, {"--help"}, {"-h"},
		{"add", "--help"}, {"remove", "--help"}, {"scan", "--help"},
		{"list", "--help"}, {"status", "--help"}, {"fetch", "--help"},
		{"dashboard", "--help"}, {"worktree", "--help"}, {"worktree", "list", "--help"},
		{"worktree", "add", "--help"}, {"worktree", "remove", "--help"},
	} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			r := c.success(args...)
			if !strings.Contains(r.stdout, "Usage:") {
				t.Fatalf("help missing usage: %q", r.stdout)
			}
		})
	}
	r := c.failure("dashboard")
	if !strings.Contains(r.stderr, "interactive terminal") || !strings.Contains(r.stderr, "status") {
		t.Fatalf("dashboard TTY error not actionable: %q", r.stderr)
	}
}

func TestExplicitPathCanBeUsedWithoutRegistration(t *testing.T) {
	c := newCLI(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "unregistered"), true)
	statuses := decode[[]gitexec.Status](t, c.success("status", repo, "--json").stdout)
	if len(statuses) != 1 || statuses[0].Path != repo {
		t.Fatalf("direct-path status = %+v", statuses)
	}
	if _, err := os.Stat(c.config); !os.IsNotExist(err) {
		t.Fatalf("direct-path status registered repo implicitly: %v", err)
	}
}

func TestFlagsAfterPathsAndEndOfOptions(t *testing.T) {
	c := newCLI(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "argument repo"), true)
	c.success("add", repo)
	before := decode[[]gitexec.Status](t, c.success("status", "--json", repo).stdout)
	after := decode[[]gitexec.Status](t, c.success("status", repo, "--json").stdout)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("option placement changed result:\nbefore=%+v\nafter=%+v", before, after)
	}
	if got := decode[[]gitexec.Status](t, c.success("status", "--json", "--", repo).stdout); !reflect.DeepEqual(got, before) {
		t.Fatalf("end-of-options selection = %+v", got)
	}
	c.failure("status", "--", "--json")
}
