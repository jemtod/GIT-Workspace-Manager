package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

func openConfig(path string) (*os.File, error) {
	var file *os.File
	err := retryFileOperation(context.Background(), func() error {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer root.Close()
		file, err = root.Open(filepath.Base(path))
		return err
	})
	return file, err
}

func retryFileOperation(ctx context.Context, operation func() error) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(lastErr, err)
		}
		lastErr = operation()
		if !errors.Is(lastErr, syscall.ERROR_ACCESS_DENIED) &&
			!errors.Is(lastErr, errorSharingViolation) &&
			!errors.Is(lastErr, errorLockViolation) {
			return lastErr
		}
		timer := time.NewTimer(lockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(lastErr, ctx.Err())
		case <-timer.C:
		}
	}
}
