package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	configVersion = 1
	lockWait      = 5 * time.Second
	lockPoll      = 20 * time.Millisecond
)

type Config struct {
	Version      int      `json:"version"`
	Repositories []string `json:"repositories"`
}

func DefaultPath() (string, error) {
	if override := os.Getenv("GWM_CONFIG"); override != "" {
		return filepath.Abs(override)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find workspace config directory: %w", err)
	}
	return filepath.Join(dir, "git-workspace-manager", "config.json"), nil
}

func CanonicalPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is empty")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", absolute, err)
	}
	return filepath.Clean(resolved), nil
}

func Load(path string) (Config, error) {
	path, err := configPath(path)
	if err != nil {
		return Config{}, err
	}
	file, err := openConfig(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{Version: configVersion, Repositories: []string{}}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read workspace config: %w", err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode workspace config: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			err = errors.New("multiple JSON values")
		}
		return Config{}, fmt.Errorf("decode workspace config trailing data: %w", err)
	}
	normalized, err := normalize(cfg)
	if err != nil {
		return Config{}, fmt.Errorf("validate workspace config: %w", err)
	}
	return normalized, nil
}

func Save(path string, cfg Config) error {
	path, err := configPath(path)
	if err != nil {
		return err
	}
	return withLock(context.Background(), path, func() error {
		return save(context.Background(), path, cfg)
	})
}

func Update(ctx context.Context, path string, fn func(*Config) error) error {
	if fn == nil {
		return errors.New("workspace update callback is nil")
	}
	path, err := configPath(path)
	if err != nil {
		return err
	}
	return withLock(ctx, path, func() error {
		cfg, err := Load(path)
		if err != nil {
			return err
		}
		if err := fn(&cfg); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return save(ctx, path, cfg)
	})
}

func configPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("workspace config path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve workspace config path: %w", err)
	}
	probe := filepath.Clean(abs)
	var missing []string
	for {
		var resolved string
		resolveErr := retryFileOperation(context.Background(), func() error {
			var err error
			resolved, err = filepath.EvalSymlinks(probe)
			return err
		})
		if resolveErr == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) {
			return "", fmt.Errorf("resolve workspace config path: %w", resolveErr)
		}
		info, statErr := os.Lstat(probe)
		if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("workspace config path %q contains a dangling symlink; restore its target before retrying", probe)
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return "", fmt.Errorf("inspect workspace config path: %w", statErr)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", fmt.Errorf("resolve workspace config path: %w", resolveErr)
		}
		missing = append(missing, filepath.Base(probe))
		probe = parent
	}
}

func normalize(cfg Config) (Config, error) {
	if cfg.Version != configVersion {
		return Config{}, fmt.Errorf("unsupported config version %d (expected %d)", cfg.Version, configVersion)
	}
	paths := make([]string, 0, len(cfg.Repositories))
	for _, path := range cfg.Repositories {
		if path == "" {
			return Config{}, errors.New("repository path is empty")
		}
		if strings.ContainsRune(path, 0) {
			return Config{}, errors.New("repository path contains a null byte")
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return Config{}, fmt.Errorf("resolve repository path %q: %w", path, err)
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if err == nil {
			absolute = resolved
		}
		paths = append(paths, filepath.Clean(absolute))
	}
	slices.Sort(paths)
	cfg.Repositories = slices.Compact(paths)
	return cfg, nil
}

func save(ctx context.Context, path string, cfg Config) error {
	normalized, err := normalize(cfg)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspace config: %w", err)
	}
	data = append(data, '\n')
	file, err := os.CreateTemp(filepath.Dir(path), ".gwm-config-*")
	if err != nil {
		return fmt.Errorf("create workspace config: %w", err)
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return fmt.Errorf("set workspace config permissions: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write workspace config: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync workspace config: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close workspace config: %w", err)
	}
	if err := retryFileOperation(ctx, func() error { return os.Rename(tempPath, path) }); err != nil {
		return fmt.Errorf("replace workspace config: %w", err)
	}
	return nil
}

func withLock(ctx context.Context, path string, fn func() error) (err error) {
	if path == "" {
		return errors.New("workspace config path is empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create workspace config directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	lockPath := path + ".lock"
	var file *os.File
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("wait for workspace config lock %q: %w", lockPath, err)
		}
		err = retryFileOperation(ctx, func() error {
			var openErr error
			file, openErr = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			return openErr
		})
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("acquire workspace config lock: %w", err)
		}
		timer := time.NewTimer(lockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("wait for workspace config lock %q: %w", lockPath, ctx.Err())
		case <-timer.C:
		}
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return fmt.Errorf("inspect workspace config lock: %w", err)
	}
	defer func() {
		closeErr := file.Close()
		current, statErr := os.Lstat(lockPath)
		var removeErr error
		if statErr == nil && os.SameFile(info, current) {
			removeErr = os.Remove(lockPath)
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			removeErr = statErr
		}
		if releaseErr := errors.Join(closeErr, removeErr); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release workspace config lock: %w", releaseErr))
		}
	}()
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fmt.Errorf("generate workspace lock token: %w", err)
	}
	if _, err := fmt.Fprintf(file, "%d %s\n", os.Getpid(), hex.EncodeToString(token[:])); err != nil {
		return fmt.Errorf("write workspace config lock: %w", err)
	}
	return fn()
}
