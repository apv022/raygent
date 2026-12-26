// Command run runs the acceptance suite and writes its report:
//
//	go run ./internal/evals/run -label master -json baseline.json -md baseline.md
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/apv022/raygent/internal/evals"
)

func main() {
	label := flag.String("label", "local", "name of this run")
	filter := flag.String("run", "", "only scenarios whose name contains this")
	jsonOut := flag.String("json", "", "write the JSON report here")
	mdOut := flag.String("md", "", "write the readable report here")
	strict := flag.Bool("strict", false, "exit 1 unless every scenario completes")
	flag.Parse()
	os.Setenv("RAYGENT_SOLDRIVE", "off") // never touch the owner's real brain
	rep, err := evals.RunAll(context.Background(), *label, *filter)
	fmt.Print(rep.Markdown())
	for path, b := range map[string][]byte{*jsonOut: rep.JSON(), *mdOut: []byte(rep.Markdown())} {
		if path == "" {
			continue
		}
		if e := os.WriteFile(path, b, 0o644); e != nil {
			err = e
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *strict && rep.Passed < rep.Total {
		os.Exit(1)
	}
}
