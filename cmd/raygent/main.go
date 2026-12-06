// Command raygent is a Sol-native personal agent.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/apv022/raygent/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
	stop()
	os.Exit(code)
}
