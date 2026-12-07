package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/solapp"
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

	c, status, err := newCore(ctx, paths, pass...)
	if err != nil {
		return err
	}
	if cl, ok := c.(interface{ Close() error }); ok {
		defer cl.Close()
	}
	n := memsol.New()
	me := n.AddPerson("me")
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		return err
	}
	api := me.Devices[0].Client(raygent.AppID)
	app := solapp.New(api, solapp.Config{Core: c, Status: status, Logf: log.Printf})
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

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	fmt.Fprintf(env.Stdout, "Raygent is running. Open:\n\n  http://%s/auth?t=%s\n\n(the link signs this browser in; Ctrl-C to stop)\n", pub, token)
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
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
