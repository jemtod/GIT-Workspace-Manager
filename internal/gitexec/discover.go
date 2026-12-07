package gitexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var skippedDirectories = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".venv": true,
	"venv": true, "node_modules": true, "vendor": true,
	".cache": true, ".tox": true, ".mypy_cache": true,
	".pytest_cache": true, "__pycache__": true,
}

func Discover(ctx context.Context, root string, maxDepth int) ([]string, error) {
	if maxDepth < 0 {
		return nil, errors.New("scan depth must be zero or greater")
	}
	abs, err := absolutePath(root)
	if err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve scan root: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("inspect scan root: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("scan root must be a directory")
	}
	found := make(map[string]bool)
	err = filepath.WalkDir(abs, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			return nil
		}
		if path != abs && skippedDirectories[entry.Name()] {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(abs, path)
		if err != nil {
			return err
		}
		depth := 0
		if rel != "." {
			depth = strings.Count(rel, string(filepath.Separator)) + 1
		}
		if depth > maxDepth {
			return filepath.SkipDir
		}
		if _, markerErr := os.Lstat(filepath.Join(path, ".git")); markerErr == nil {
			if repo, inspectErr := Root(ctx, path); inspectErr == nil {
				found[repo] = true
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if depth == maxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	paths := make([]string, 0, len(found))
	for path := range found {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if err != nil {
		return paths, fmt.Errorf("scan repositories: %w", err)
	}
	return paths, nil
}
