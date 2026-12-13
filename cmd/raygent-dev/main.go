// Command raygent-dev runs Raygent's UI against an in-memory Sol and a scripted fake core, so
// the UI can be developed and screenshot-tested without a model or a Sol daemon. The memsol
// fake is served at /_sol/ on the origin, where the real daemon's bridge is.
//
//	go run ./cmd/raygent-dev    # http://127.0.0.1:8795/
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8795", "address of the UI")
	delay := flag.Duration("delay", 150*time.Millisecond, "pause between streamed pieces of a task")
	note := flag.String("note", "Demo core: scripted answers, not the real agent.", "banner text (empty for none, as in screenshots)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *addr, *delay, *note); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr string, delay time.Duration, note string) error {
	n := memsol.New()
	me := n.AddPerson("Alice")
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		return err
	}
	c := me.Devices[0].Client(raygent.AppID)
	artDir, err := os.MkdirTemp("", "raygent-dev-artifacts-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(artDir)
	arts, err := artifact.Open(artDir)
	if err != nil {
		return err
	}
	fc := fakecore.New("laptop", fakecore.Options{Delay: delay, Seed: true, Artifacts: arts})
	app := solapp.New(c, solapp.Config{Core: fc, Artifacts: artifact.Local{Store: arts}, Logf: log.Printf, Status: func(context.Context) solapp.Status {
		return solapp.Status{ModelConfigured: true, Model: "demo-model", Sandbox: sandbox.Status{Available: true, Landlock: 4, NetNS: true, RootFS: "alpine-3.21"},
			Note: note}
	}})
	me.Install(m, app.Handler())
	if err := app.Start(ctx); err != nil {
		return err
	}
	bridge := http.StripPrefix("/_sol", memsol.NewServer(n))
	tok := c.Token()
	front := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_sol/v1/") {
			r.Header.Set("Authorization", "Bearer "+tok)
			bridge.ServeHTTP(w, r)
			return
		}
		r.Header.Set("Sol-Person", me.ID)
		r.Header.Set("Sol-Device", me.Devices[0].ID)
		r.Header.Set("Sol-Self", "1")
		app.Handler().ServeHTTP(w, r)
	})
	srv := &http.Server{Addr: addr, Handler: front}
	go func() {
		if err := srv.ListenAndServe(); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
	}()
	fmt.Printf("Raygent dev UI is running with a scripted fake core.\n  http://%s/\nA Coder session streams text, tool calls, a denial and a confirmation; a Chat session that asks for a wave simulator opens the Canvas. Ctrl-C to stop.\n", addr)
	<-ctx.Done()
	return srv.Close()
}
