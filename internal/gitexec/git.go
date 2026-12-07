package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const commandTimeout = 30 * time.Second

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := b.limit - b.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return n, nil
}

func run(ctx context.Context, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	gitArgs := append([]string{"-C", path, "-c", "color.ui=false", "-c", "credential.interactive=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Env = environment()
	cmd.WaitDelay = 2 * time.Second
	var stdout bytes.Buffer
	stderr := limitedBuffer{limit: 4096}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], ctx.Err())
	}
	message := strings.TrimSpace(stderr.String())
	if message != "" {
		return nil, fmt.Errorf("git %s: %s: %w", args[0], message, err)
	}
	return nil, fmt.Errorf("git %s: %w", args[0], err)
}

func environment() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(key), "GIT_") || key == "LC_ALL" {
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=yes",
	)
}

func absolutePath(path string) (string, error) {
	if path == "" {
		return "", errors.New("path must not be empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	return filepath.Clean(abs), nil
}

func Root(ctx context.Context, path string) (string, error) {
	abs, err := absolutePath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("inspect repository path: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("repository path must be a directory")
	}
	out, err := run(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := filepath.FromSlash(strings.TrimSuffix(string(out), "\n"))
	if root == "" {
		return "", errors.New("git returned an empty repository root")
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	return filepath.Clean(root), nil
}

func Fetch(ctx context.Context, path string) error {
	root, err := Root(ctx, path)
	if err != nil {
		return err
	}
	_, err = run(ctx, root, "fetch", "--all", "--no-recurse-submodules")
	return err
}
