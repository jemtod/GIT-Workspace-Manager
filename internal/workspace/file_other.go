//go:build !windows

package workspace

import (
	"context"
	"os"
)

func openConfig(path string) (*os.File, error) {
	return os.Open(path)
}

func retryFileOperation(ctx context.Context, operation func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return operation()
}
