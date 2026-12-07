package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	xterm "golang.org/x/term"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/tui"
)

// cmdTUI opens the full-screen terminal UI in the working directory.
func cmdTUI(ctx context.Context, g globals, args []string, env Env) error {
	o := CoreOptions{Paths: g.paths, Verbose: g.verbose} // no log: it would scribble over the screen
	o.Sol = SolLink(ctx, g.paths)
	rest := o.ParseFlags(args)
	b, err := BuildCore(o)
	if err != nil && strings.Contains(err.Error(), "[models.main]") {
		// First run: ask for a model here, then start.
		if err := askModel(g, env); err != nil {
			return err
		}
		b, err = BuildCore(o)
	}
	if err != nil {
		return err
	}
	defer b.Agent.Close()
	return tui.Run(ctx, b.Agent, tui.Options{
		Model: b.Model, Node: b.Agent.Node(), Auto: b.Auto, Shell: b.Shell, WorkDir: b.WorkDir,
		Models: b.Models, SwitchModel: b.SwitchModel,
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

// askModel sets up the main model from three questions in the terminal.
func askModel(g globals, env Env) error {
	in := bufio.NewReader(env.Stdin)
	ask := func(q, def string) string {
		if def != "" {
			fmt.Fprintf(env.Stderr, "%s [%s]: ", q, def)
		} else {
			fmt.Fprintf(env.Stderr, "%s: ", q)
		}
		line, _ := in.ReadString('\n')
		if line = strings.TrimSpace(line); line == "" {
			return def
		}
		return line
	}
	fmt.Fprintln(env.Stderr, "Raygent needs a model: any OpenAI-compatible endpoint.")
	fmt.Fprintln(env.Stderr, "  OpenAI      https://api.openai.com/v1      e.g. gpt-4.1-mini")
	fmt.Fprintln(env.Stderr, "  OpenRouter  https://openrouter.ai/api/v1   e.g. qwen/qwen3-coder")
	url := ask("Endpoint", "https://api.openai.com/v1")
	def := "gpt-4.1-mini"
	if strings.Contains(url, "openrouter") {
		def = "qwen/qwen3-coder"
	}
	model := ask("Model", def)
	fmt.Fprint(env.Stderr, "API key (not shown): ")
	var key string
	if f, ok := env.Stdin.(*os.File); ok && xterm.IsTerminal(int(f.Fd())) {
		b, err := xterm.ReadPassword(int(f.Fd()))
		fmt.Fprintln(env.Stderr)
		if err != nil {
			return err
		}
		key = strings.TrimSpace(string(b))
	} else {
		key = ask("", "")
	}
	if err := SetupModel(g.paths, url, model, key); err != nil {
		return err
	}
	fmt.Fprintln(env.Stderr, "Saved. Change it any time in the web UI's settings (raygent web).")
	return nil
}
