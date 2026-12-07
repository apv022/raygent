// Command raygent is a Sol-native personal agent. Started by Sol (SOL_API and SOL_APP_TOKEN set)
// with no arguments, or as `raygent serve`, it runs the Sol app: the web UI and actions on
// SOL_APP_LISTEN. Otherwise it is the command line (internal/cli).
//
// External mode (the Android APK): when RAYGENT_UI_SECRET is set it listens on a free loopback
// port instead and prints "RAYGENT_LISTEN 127.0.0.1:<port>" as its first stdout line. Exit
// status 3 means Sol refused the token (connect again).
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
	var code int
	if secret := os.Getenv("RAYGENT_UI_SECRET"); secret != "" && os.Getenv("SOL_API") == "" && len(os.Args) == 1 {
		_ = os.Unsetenv("RAYGENT_UI_SECRET")
		code = serveAndroid(ctx, secret)
	} else if args := os.Args[1:]; runsAsSolApp(args) {
		code = serveSol(ctx)
	} else {
		code = cli.Run(ctx, args, cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			Commands: map[string]func(context.Context, cli.Globals, []string, cli.Env) error{"web": cmdWeb}})
	}
	stop()
	os.Exit(code)
}

// runsAsSolApp reports whether this invocation is Sol starting the app: no arguments with
// Sol's environment, or the explicit `serve`.
func runsAsSolApp(args []string) bool {
	if len(args) == 1 && args[0] == "serve" {
		return true
	}
	return len(args) == 0 && os.Getenv("SOL_API") != "" && os.Getenv("SOL_APP_TOKEN") != ""
}
