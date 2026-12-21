package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/apv022/raygent/internal/appcore"
	"github.com/apv022/raygent/internal/cli"
	"log"
	"net"
	"os"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/remote"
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
	controlSecret := os.Getenv("RAYGENT_NATIVE_VOICE_SECRET")
	_ = os.Unsetenv("RAYGENT_NATIVE_VOICE_SECRET")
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
	link := sollink.FromAPI(api, raygent.AppID)
	cli.UseSol(link) // Raypass keys through the app API (a phone has no sol command)
	// The desktop app can now retrieve selected blobs. Don't start a new
	// recursive mirror into local agent state on a desktop without SolDrive.
	syncBrain := secret != "" && config.SolDrive() == "" && os.Getenv("RAYGENT_SOLDRIVE") != "off"
	if syncBrain {
		pullBrain(ctx, link, paths.AgentDir)
	}
	c, status, err := appcore.New(ctx, paths, link)
	if err != nil {
		log.Print(err)
		return exitFail
	}
	// Logs carry no session content: the app never passes prompts or tool output to Logf.
	defer c.Close()
	if syncBrain {
		go func() {
			t := time.NewTicker(5 * time.Minute)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if pullBrain(ctx, link, paths.AgentDir) > 0 {
						_ = c.Rebuild() // new rules or config; memory and skills are read per session anyway
					}
				}
			}
		}()
	}
	app := solapp.New(api, solapp.Config{Core: c, Status: status, Artifacts: c, Setup: c.Setup, Learning: c, Settings: c, Library: c.Library(),
		Remote: remote.Handler(c), Drive: link, Logf: log.Printf})
	if secret == "" {
		stop, err := localcli.Serve(ctx, c, true)
		if err != nil {
			log.Printf("local terminal unavailable: %v", err)
		} else {
			defer stop()
			localcli.InstallLauncher(log.Printf)
		}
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
	return report(sol.ServeListener(ctx, ln, api, app.AndroidExternalHandler(addr, secret, controlSecret)), ctx)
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

// pullBrain mirrors SolDrive's Raygent/ folder into this device's agent directory and returns
// how many files changed. Failures are logged: the agent runs on what it has.
func pullBrain(ctx context.Context, link *sollink.Link, dir string) int {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	n, err := link.PullFolder(ctx, "Raygent", dir)
	if err != nil {
		log.Printf("brain not pulled from SolDrive: %v", err)
	} else if n > 0 {
		log.Printf("brain: %d files updated from SolDrive", n)
	}
	return n
}
