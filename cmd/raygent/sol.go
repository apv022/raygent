package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

// Exit codes of the Sol app mode.
const (
	exitFail         = 1
	exitUnauthorized = 3 // Sol no longer accepts the token: the APK asks to connect again
)

// serveSol runs the Sol app until ctx ends and returns the exit code.
func serveSol(ctx context.Context) int {
	log.SetFlags(0)
	log.SetPrefix("raygent: ")
	secret := os.Getenv("RAYGENT_UI_SECRET")
	_ = os.Unsetenv("RAYGENT_UI_SECRET")
	api, err := sol.FromEnv()
	if err != nil {
		log.Print(err)
		return exitFail
	}
	_ = os.Unsetenv("SOL_APP_TOKEN")
	paths, err := config.ResolvePaths(config.Paths{})
	if err != nil {
		log.Print(err)
		return exitFail
	}
	c, status, err := newCore(ctx, paths, sollink.FromAPI(api, raygent.AppID))
	if err != nil {
		log.Print(err)
		return exitFail
	}
	// Logs carry no session content: the app never passes prompts or tool output to Logf.
	defer c.Close()
	app := solapp.New(api, solapp.Config{Core: c, Status: status, Setup: c.Setup, Learning: c, Settings: c, Logf: log.Printf})
	if secret == "" {
		return report(app.Run(ctx), ctx)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Print(err)
		return exitFail
	}
	if err := app.Start(ctx); err != nil {
		return report(err, ctx)
	}
	addr := ln.Addr().String()
	fmt.Println("RAYGENT_LISTEN " + addr)
	return report(sol.ServeListener(ctx, ln, api, app.ExternalHandler(addr, secret)), ctx)
}

func report(err error, ctx context.Context) int {
	if err == nil || ctx.Err() != nil {
		return 0
	}
	log.Print(err)
	if errors.Is(err, sol.ErrUnauthorized) {
		return exitUnauthorized
	}
	return exitFail
}
