// Command run runs the acceptance suite and writes its report:
//
//	go run ./internal/evals/run -label master -json baseline.json -md baseline.md
//	go run ./internal/evals/run -run shell,batch-lazy       some of it
//	go run ./internal/evals/run -box -slow                  with rootless Podman, and what takes minutes
//	go run ./internal/evals/run -before baseline.json       next to an earlier run
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/apv022/raygent/internal/evals"
)

func main() {
	evals.Child()
	label := flag.String("label", "local", "name of this run")
	filter := flag.String("run", "", "only these groups, or scenarios whose name contains one of these words (by comma)")
	jsonOut := flag.String("json", "", "write the JSON report here")
	mdOut := flag.String("md", "", "write the readable report here")
	before := flag.String("before", "", "compare with this JSON report")
	show := flag.String("show", "", "print this JSON report again instead of running anything")
	strict := flag.Bool("strict", false, "exit 1 unless every scenario that ran completes")
	box := flag.Bool("box", os.Getenv("RAYGENT_EVALS_PODMAN") == "1", "also run the scenarios in rootless Podman")
	slow := flag.Bool("slow", os.Getenv("RAYGENT_EVALS_SLOW") == "1", "also run the scenarios that take minutes")
	jobs := flag.Int("jobs", 0, "scenarios side by side")
	keep := flag.Bool("keep", false, "keep the scenarios' folders and print them")
	fixture := flag.String("fixture", "", "write a runner's folders with this version's own code here, and stop")
	flag.Parse()
	fail := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if *fixture != "" {
		fail(evals.WriteFixture(context.Background(), *fixture))
		return
	}
	var rep evals.Report
	if *show != "" {
		b, err := os.ReadFile(*show)
		fail(err)
		fail(json.Unmarshal(b, &rep))
	} else {
		rep = evals.RunAll(context.Background(), evals.Options{Label: *label, Filter: *filter, Boxes: *box, Slow: *slow, Jobs: *jobs, Keep: *keep})
	}
	out := rep.Markdown()
	if *before != "" {
		var old evals.Report
		b, err := os.ReadFile(*before)
		fail(err)
		fail(json.Unmarshal(b, &old))
		out = evals.Compare(old, rep) + "\n" + out
	}
	fmt.Print(out)
	for path, b := range map[string][]byte{*jsonOut: rep.JSON(), *mdOut: []byte(out)} {
		if path != "" {
			fail(os.WriteFile(path, b, 0o644))
		}
	}
	if *strict && rep.Passed < rep.Total {
		os.Exit(1)
	}
}
