package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"github.com/apv022/raygent/internal/appcore"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// cmdWeb runs Raygent with its web UI and no Sol daemon: an in-memory Sol stands in for the
// one-person, one-device case, and the UI is served the way the Android app serves it
// (solapp.ExternalHandler): a secret cookie, the exact Host, same-origin writes. The sign-in
// link sets the cookie; its token is kept in the config dir so a bookmark keeps working.
func cmdWeb(ctx context.Context, g cli.Globals, args []string, env cli.Env) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	listen := fs.String("listen", "127.0.0.1:8795", "address to listen on")
	public := fs.String("public", "", "host:port the browser uses, if not the listen address (containers)")
	var pass []string
	var rest []string
	for _, a := range args {
		if a == "--dev-unsandboxed" || a == "--auto" {
			pass = append(pass, a)
		} else {
			rest = append(rest, a)
		}
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	pub := *public
	if pub == "" {
		pub = *listen
	}
	paths, err := config.ResolvePaths(g.Paths)
	if err != nil {
		return err
	}
	token, err := webToken(paths.ConfigDir)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	link := cli.SolLink(ctx, paths)
	if link != nil {
		fmt.Fprintln(env.Stdout, "Connected to Sol: your Sol apps are the agent's tools.")
	}
	return serveStandalone(ctx, paths, ln, pub, token, pass, link, func() {
		fmt.Fprintf(env.Stdout, "Raygent is running. Open:\n\n  http://%s/auth?t=%s\n\n(the link signs this browser in; Ctrl-C to stop)\n", pub, token)
	})
}

// serveStandalone serves the agent and its UI on ln with an in-memory Sol standing in for the
// daemon. pub is the host:port browsers use; token is the UI cookie's value. ready is called
// once the listener is serving.
func serveStandalone(ctx context.Context, paths config.Paths, ln net.Listener, pub, token string, args []string, link *sollink.Link, ready func()) error {
	c, status, err := appcore.New(ctx, paths, link, args...)
	if err != nil {
		return err
	}
	defer c.Close()
	if runtime.GOOS != "android" && os.Getenv("ANDROID_ROOT") == "" {
		stop, err := localcli.Serve(ctx, c, false)
		if err != nil {
			log.Printf("local terminal unavailable: %v", err)
		} else {
			defer stop()
		}
	}
	n := memsol.New()
	me := n.AddPerson("me")
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		return err
	}
	api := me.Devices[0].Client(raygent.AppID)
	app := solapp.New(api, solapp.Config{Core: c, Status: status, Artifacts: c, Setup: c.Setup, Learning: c, Settings: c, Library: c.Library(), Logf: log.Printf})
	me.Install(m, app.Handler())
	if err := app.Start(ctx); err != nil {
		return err
	}
	inner := app.ExternalHandler(pub, token)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth" {
			t := r.URL.Query().Get("t")
			if r.Host != pub || subtle.ConstantTimeCompare([]byte(t), []byte(token)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: solapp.UICookie, Value: token, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		inner.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ready()
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// serveAndroid is the APK's mode: started with RAYGENT_UI_SECRET and no Sol, it listens on a
// free loopback port, prints "RAYGENT_LISTEN 127.0.0.1:<port>" and serves the UI to the app's
// WebView, which holds the secret as its cookie.
func serveAndroid(ctx context.Context, secret string) int {
	log.SetFlags(0)
	log.SetPrefix("raygent: ")
	paths, err := config.ResolvePaths(config.Paths{})
	if err != nil {
		log.Print(err)
		return exitFail
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Print(err)
		return exitFail
	}
	addr := ln.Addr().String()
	err = serveStandalone(ctx, paths, ln, addr, secret, nil, nil, func() { fmt.Println("RAYGENT_LISTEN " + addr) })
	if err != nil && ctx.Err() == nil {
		log.Print(err)
		return exitFail
	}
	return 0
}

// webToken returns the UI token kept in dir/web-token, creating it on first use.
func webToken(dir string) (string, error) {
	f := filepath.Join(dir, "web-token")
	if b, err := os.ReadFile(f); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b[:])
	return t, os.WriteFile(f, []byte(t+"\n"), 0o600)
}
