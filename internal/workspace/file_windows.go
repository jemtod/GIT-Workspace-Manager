package workspace

import (
	"context"
	"errors"
	"syscall"
	"time"
)

const (
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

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
