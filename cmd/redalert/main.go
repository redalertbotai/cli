// Package main is the entrypoint of the redalert command-line client.
package main

import (
	"context"
	"os"

	"github.com/redalertbotai/red-alert-bot-cli/internal/cli"
)

// main runs the command tree and exits with its code. Execute has already
// printed any error to stderr after redaction, so the error is not reprinted.
func main() {
	ctx := context.Background()
	code, _ := cli.Execute(ctx, os.Args[1:])
	os.Exit(code)
}
