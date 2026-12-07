package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jemtod/GIT-Workspace-Manager/internal/app"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := app.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, version)
	stop()
	os.Exit(code)
}
