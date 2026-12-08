// Package main is the entrypoint of the redalert command-line client.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/redalertbotai/cli/internal/cli"
)

// main runs the command tree and exits with its code. Interrupt and termination
// signals cancel the context, so in-flight submissions and polls stop promptly.
// Execute has already printed any error to stderr after redaction, so the error
// is not reprinted.
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code, _ := cli.Execute(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
