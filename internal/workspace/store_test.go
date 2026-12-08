package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultPath(t *testing.T) {
	t.Setenv("GWM_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "git-workspace-manager", "config.json"); path != want {
		t.Fatalf("DefaultPath() = %q, want %q", path, want)
	}
	t.Setenv("GWM_CONFIG", "custom registry.json")
	path, err = DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs("custom registry.json")
	if err != nil {
		t.Fatal(err)
	}
	if path != want {
		t.Fatalf("override = %q, want %q", path, want)
	}
}

func TestMissingConfigDoesNotCreateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not created")
	cfg, err := Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != 1 || cfg.Repositories == nil || len(cfg.Repositories) != 0 {
		t.Fatalf("unexpected initial config: %#v", cfg)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load created config directory, stat error: %v", err)
	}
}

func TestSaveRoundTripNormalizesPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings", "registry.json")
	a := filepath.Join(dir, "repo alpha")
	b := filepath.Join(dir, "repo beta")
	for _, repo := range []string{a, b} {
		if err := os.Mkdir(repo, 0700); err != nil {
			t.Fatal(err)
		}
	}
	input := Config{Version: 1, Repositories: []string{b, a, b, a + string(filepath.Separator) + "."}}
	if err := Save(path, input); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	canonicalA, err := CanonicalPath(a)
	if err != nil {
		t.Fatal(err)
	}
	canonicalB, err := CanonicalPath(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{canonicalA, canonicalB}
	slices.Sort(want)
	if !slices.Equal(cfg.Repositories, want) {
		t.Fatalf("repositories = %#v, want %#v", cfg.Repositories, want)
	}
	if len(input.Repositories) != 4 {
		t.Fatal("Save mutated caller's repository list")
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
			info, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Fatalf("%s permissions = %o, want %o", name, got, want)
			}
		}
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock was not released: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "registry.json" {
		t.Fatalf("temporary files remain: %v", entries)
	}
}

func TestEmptyRepositoriesSerializeAsArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"repositories": []`) {
		t.Fatalf("empty repository list was not an array: %s", data)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	for name, data := range map[string]string{
		"empty":        "",
		"malformed":    "{",
		"null":         "null",
		"unknown":      `{"version":1,"repositories":[],"other":true}`,
		"version":      `{"version":2,"repositories":[]}`,
		"zero version": `{"repositories":[]}`,
		"trailing":     `{"version":1,"repositories":[]} false`,
		"garbage":      `{"version":1,"repositories":[]} ???`,
		"empty path":   `{"version":1,"repositories":[""]}`,
		"null path":    `{"version":1,"repositories":[null]}`,
		"null byte":    `{"version":1,"repositories":["/repo\u0000"]}`,
		"wrong type":   `{"version":1,"repositories":[3]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("Load accepted %s", data)
			}
		})
	}
}

func TestMissingRepositorySurvivesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	missing := filepath.Join(dir, "removed repository")
	if err := Save(path, Config{Version: 1, Repositories: []string{missing}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Repositories, []string{missing}) {
		t.Fatalf("missing repository discarded: %#v", cfg)
	}
}

func TestCanonicalPathAndSymlinkDeduplication(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repository")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	want, err := CanonicalPath(repo)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CanonicalPath(alias)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("symlink canonical path = %q, want %q", got, want)
	}
	path := filepath.Join(dir, "config.json")
	if err := Save(path, Config{Version: 1, Repositories: []string{repo, alias}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Repositories, []string{want}) {
		t.Fatalf("symlink duplicate not removed: %#v", cfg)
	}
	if _, err := CanonicalPath(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing path error = %v", err)
	}
	if _, err := CanonicalPath(""); err == nil {
		t.Fatal("empty path accepted")
	}
}

func TestConfigSymlinkWritesPreserveAliasAndUpdateTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "config.json")
	if err := Save(target, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(dir, "repo")
	if err := Update(context.Background(), alias, func(cfg *Config) error {
		cfg.Repositories = append(cfg.Repositories, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(alias); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config alias was replaced: %v, %v", info, err)
	}
	cfg, err := Load(target)
	if err != nil || !slices.Equal(cfg.Repositories, []string{path}) {
		t.Fatalf("config target was not updated: %+v, %v", cfg, err)
	}
	if err := Save(alias, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(alias); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("Save replaced config alias: %v, %v", info, err)
	}
	cfg, err = Load(target)
	if err != nil || len(cfg.Repositories) != 0 {
		t.Fatalf("Save did not update symlink target: %+v, %v", cfg, err)
	}
}

func TestConcurrentConfigAliasesUseSameLock(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target", "config.json")
	if err := Save(target, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	fileAlias := filepath.Join(dir, "file-alias.json")
	if err := os.Symlink(target, fileAlias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dirAlias := filepath.Join(dir, "dir-alias")
	if err := os.Symlink(filepath.Dir(target), dirAlias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	aliases := []string{target, fileAlias, filepath.Join(dirAlias, "config.json")}
	const writers = 18
	errorsCh := make(chan error, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			<-start
			errorsCh <- Update(context.Background(), aliases[i%len(aliases)], func(cfg *Config) error {
				cfg.Repositories = append(cfg.Repositories, filepath.Join(dir, fmt.Sprintf("repo-%02d", i)))
				return nil
			})
		})
	}
	close(start)
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, alias := range aliases {
		cfg, err := Load(alias)
		if err != nil || len(cfg.Repositories) != writers {
			t.Fatalf("alias %q lost concurrent updates: %+v, %v", alias, cfg, err)
		}
	}
}

func TestMissingConfigUnderDirectoryAliasUsesTargetLock(t *testing.T) {
	dir := t.TempDir()
	targetDir := filepath.Join(dir, "target")
	if err := os.Mkdir(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(targetDir, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(alias, "new", "settings", "config.json")
	canonicalTarget, err := filepath.EvalSymlinks(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonicalTarget, "new", "settings", "config.json")
	got, err := configPath(path)
	if err != nil || got != want {
		t.Fatalf("config path with missing descendants: got %q, %v; want %q", got, err, want)
	}
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(want); err != nil {
		t.Fatalf("config was not saved through directory alias: %v", err)
	}
}

func TestDanglingConfigSymlinkMutationIsRejected(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "missing.json")
	alias := filepath.Join(dir, "alias.json")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, mutate := range []func() error{
		func() error { return Save(alias, Config{Version: 1}) },
		func() error {
			return Update(context.Background(), alias, func(*Config) error { return nil })
		},
	} {
		if err := mutate(); err == nil || !strings.Contains(err.Error(), "dangling symlink") {
			t.Fatalf("dangling alias mutation: %v", err)
		}
	}
	if info, err := os.Lstat(alias); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling alias was replaced: %v, %v", info, err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling alias target unexpectedly created: %v", err)
	}
}

func TestFailedMutationDoesNotReplaceConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("mutation failed")
	if err := Update(context.Background(), path, func(cfg *Config) error {
		cfg.Repositories = append(cfg.Repositories, "/not saved")
		return wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("Update error = %v, want %v", err, wantErr)
	}
	if err := Save(path, Config{Version: 2}); err == nil {
		t.Fatal("Save accepted unsupported version")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("failed write changed original config:\nbefore: %s\nafter: %s", before, after)
	}
	if err := Update(context.Background(), path, nil); err == nil {
		t.Fatal("nil callback accepted")
	}
}

func TestConcurrentUpdatesDoNotLoseRepositories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	const writers = 20
	errorsCh := make(chan error, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errorsCh <- Update(context.Background(), path, func(cfg *Config) error {
				cfg.Repositories = append(cfg.Repositories, filepath.Join(dir, fmt.Sprintf("repo-%02d", i)))
				return nil
			})
		}()
	}
	close(start)
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Repositories) != writers {
		t.Fatalf("lost concurrent updates: got %d repositories, want %d", len(cfg.Repositories), writers)
	}
}

func TestReadersNeverSeePartialSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, Config{Version: 1, Repositories: []string{filepath.Join(dir, "repo-0000")}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	readerErr := make(chan error, 1)
	go func() {
		defer close(readerErr)
		for {
			select {
			case <-done:
				return
			default:
			}
			cfg, err := Load(path)
			if err != nil {
				readerErr <- err
				return
			}
			if cfg.Version != 1 || len(cfg.Repositories) == 0 || (len(cfg.Repositories)-1)%50 != 0 {
				readerErr <- fmt.Errorf("reader saw an incomplete config: %+v", cfg)
				return
			}
			for j, repo := range cfg.Repositories {
				if repo != filepath.Join(dir, fmt.Sprintf("repo-%04d", j)) {
					readerErr <- fmt.Errorf("reader saw an incomplete repository list: %v", cfg.Repositories)
					return
				}
			}
		}
	}()
	for i := range 15 {
		paths := make([]string, 1+i*50)
		for j := range paths {
			paths[j] = filepath.Join(dir, fmt.Sprintf("repo-%04d", j))
		}
		if err := Save(path, Config{Version: 1, Repositories: paths}); err != nil {
			close(done)
			<-readerErr
			t.Fatal(err)
		}
	}
	close(done)
	if err := <-readerErr; err != nil {
		t.Fatal(err)
	}
}

func TestWaitingForLockCanBeCancelledAndLeavesLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	lockPath := path + ".lock"
	const owner = "another writer\n"
	if err := os.WriteFile(lockPath, []byte(owner), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	called := false
	err := Update(ctx, path, func(cfg *Config) error {
		called = true
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Update error = %v, want deadline exceeded", err)
	}
	if called {
		t.Fatal("mutation called without acquiring lock")
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != owner {
		t.Fatalf("another writer's lock changed: %q", data)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled write created config: %v", err)
	}
}

func TestCancelledContextDoesNotCreateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-created", "config.json")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Update(ctx, path, func(cfg *Config) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Update error = %v, want canceled", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled update created directory: %v", err)
	}
}

func TestReleaseDoesNotDeleteReplacementLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not permit replacing an open lock file")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	lockPath := path + ".lock"
	const replacement = "replacement writer\n"
	err := Update(context.Background(), path, func(cfg *Config) error {
		if err := os.Remove(lockPath); err != nil {
			return err
		}
		return os.WriteFile(lockPath, []byte(replacement), 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("replacement lock removed: %v", err)
	}
	if string(data) != replacement {
		t.Fatalf("replacement lock contents = %q", data)
	}
}
