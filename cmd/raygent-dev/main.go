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
	"time"

	"github.com/apv022/raygent/internal/devserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8795", "address of the UI")
	delay := flag.Duration("delay", 150*time.Millisecond, "pause between streamed pieces of a task")
	note := flag.String("note", "Demo core: scripted answers, not the real agent.", "banner text (empty for none, as in screenshots)")
	showcase := flag.Bool("showcase", true, "seed a chat for every state the UI can show")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *addr, *delay, *note, *showcase); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr string, delay time.Duration, note string, showcase bool) error {
	s, err := devserver.New(ctx, devserver.Options{Delay: delay, Note: note, Showcase: showcase, Logf: log.Printf})
	if err != nil {
		return err
	}
	defer s.Close()
	srv := &http.Server{Addr: addr, Handler: s}
	go func() {
		if err := srv.ListenAndServe(); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
	}()
	fmt.Printf("Raygent dev UI is running with a scripted fake core.\n  http://%s/\nA Coder session streams text, tool calls, a denial and a confirmation; a Chat session that asks for a wave simulator opens the Canvas. Ctrl-C to stop.\n", addr)
	<-ctx.Done()
	return srv.Close()
}
