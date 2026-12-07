package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Worktree struct {
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	Head     string `json:"head"`
	Bare     bool   `json:"bare"`
	Detached bool   `json:"detached"`
	Locked   bool   `json:"locked"`
	Prunable bool   `json:"prunable"`
}

func Worktrees(ctx context.Context, path string) ([]Worktree, error) {
	root, err := Root(ctx, path)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	return parseWorktrees(out)
}

func parseWorktrees(out []byte) ([]Worktree, error) {
	result := make([]Worktree, 0)
	var current Worktree
	for _, raw := range bytes.Split(out, []byte{0}) {
		record := string(raw)
		if record == "" {
			if current.Path != "" {
				result = append(result, current)
				current = Worktree{}
			}
			continue
		}
		key, value, _ := strings.Cut(record, " ")
		switch key {
		case "worktree":
			if current.Path != "" {
				return nil, errors.New("invalid git worktree record separator")
			}
			current.Path = filepath.Clean(filepath.FromSlash(value))
		case "HEAD":
			current.Head = value
		case "branch":
			current.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "bare":
			current.Bare = true
		case "detached":
			current.Detached = true
		case "locked":
			current.Locked = true
		case "prunable":
			current.Prunable = true
		}
	}
	if current.Path != "" {
		result = append(result, current)
	}
	return result, nil
}

func AddWorktree(ctx context.Context, repo, path, branch string, createBranch bool) error {
	root, err := Root(ctx, repo)
	if err != nil {
		return err
	}
	abs, err := absolutePath(path)
	if err != nil {
		return err
	}
	if branch == "" || strings.HasPrefix(branch, "-") {
		return errors.New("branch must be a nonempty branch name without a leading dash")
	}
	if _, err := run(ctx, root, "check-ref-format", "--branch", branch); err != nil {
		return err
	}
	args := []string{"worktree", "add"}
	if createBranch {
		args = append(args, "-b", branch)
	}
	args = append(args, "--", abs)
	if !createBranch {
		args = append(args, branch)
	}
	_, err = run(ctx, root, args...)
	return err
}

func RemoveWorktree(ctx context.Context, repo, path string) error {
	root, err := Root(ctx, repo)
	if err != nil {
		return err
	}
	abs, err := absolutePath(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = resolved
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("resolve worktree path: %w", err)
	}
	trees, err := Worktrees(ctx, root)
	if err != nil {
		return err
	}
	found := false
	for _, tree := range trees {
		if filepath.Clean(tree.Path) == filepath.Clean(abs) {
			found = true
			break
		}
	}
	if !found {
		return errors.New("path is not a registered worktree of this repository")
	}
	ignored, err := run(ctx, abs, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return fmt.Errorf("inspect worktree for ignored files before removal: %w", err)
	}
	if len(ignored) != 0 {
		return errors.New("worktree contains ignored files or directories; move them outside the worktree before retrying removal")
	}
	tracked, err := run(ctx, abs, "ls-files", "-v", "-z")
	if err != nil {
		return fmt.Errorf("inspect worktree index before removal: %w", err)
	}
	for _, entry := range bytes.Split(tracked, []byte{0}) {
		if len(entry) > 0 && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
			return errors.New("worktree has skip-worktree or assume-unchanged index flags, so local changes cannot be verified; clear those flags or disable sparse checkout before retrying removal")
		}
	}
	_, err = run(ctx, root, "worktree", "remove", "--", abs)
	return err
}
