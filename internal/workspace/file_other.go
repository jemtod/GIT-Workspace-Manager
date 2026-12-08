//go:build !windows

package workspace

import "context"

func retryFileOperation(ctx context.Context, operation func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return operation()
}
