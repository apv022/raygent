package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/tui"
)

// cmdTUI opens the full-screen terminal UI in the working directory.
func cmdTUI(ctx context.Context, g globals, args []string, env Env) error {
	o := CoreOptions{Paths: g.paths, Verbose: g.verbose} // no log: it would scribble over the screen
	rest := o.ParseFlags(args)
	b, err := BuildCore(o)
	if err != nil {
		return err
	}
	defer b.Agent.Close()
	return tui.Run(ctx, b.Agent, tui.Options{
		Model: b.Model, Node: b.Agent.Node(), Auto: b.Auto, Shell: b.Shell,
		Prompt: strings.TrimSpace(strings.Join(rest, " ")),
		Draft: func(ctx context.Context, id core.SessionID) (string, error) {
			t, err := b.Agent.Transcript(ctx, id)
			if err != nil {
				return "", err
			}
			return b.Learner.Draft(ctx, t)
		},
		Learned: func() string {
			sk, mem := b.Learner.List()
			var s strings.Builder
			fmt.Fprintf(&s, "Memory: %d files", len(mem))
			for _, m := range mem {
				s.WriteString("\n  " + m.Name)
			}
			fmt.Fprintf(&s, "\nSkills: %d", len(sk))
			for _, k := range sk {
				fmt.Fprintf(&s, "\n  %s (%s) %s", k.Name, k.State, k.Description)
			}
			return s.String()
		},
	})
}
