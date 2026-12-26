package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	xterm "golang.org/x/term"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/tui"
)

// cmdTUI opens the full-screen terminal UI in the working directory.
func cmdTUI(ctx context.Context, g globals, args []string, env Env) error {
	o := CoreOptions{Paths: g.paths, Verbose: g.verbose} // no log: it would scribble over the screen
	choice, tail, err := targetArgs(args)
	if err != nil {
		return err
	}
	rest := o.ParseFlags(tail)
	if (choice == "" || choice == "local") && g.paths == (config.Paths{}) {
		c, i, err := localcli.Connect(ctx)
		if err != nil || c != nil {
			if err != nil {
				return err
			}
			where, project := "Shared Raygent app", ""
			if o.WorkDir != "" {
				project, err = filepath.Abs(o.WorkDir)
				if err != nil {
					return err
				}
				where = project + " · Coder /work"
			}
			return tui.Run(ctx, c, tui.Options{Node: i.Node, Model: i.Model, Prompt: joinArgs(rest),
				Remote: true, WorkDir: where, Project: project, Shell: i.Sandbox})
		}
	}
	o.Sol = SolLink(ctx, g.paths)
	c, i, err := terminalTarget(ctx, g.paths, o.Sol, choice)
	if err != nil {
		return err
	}
	if c != nil {
		return tui.Run(ctx, c, tui.Options{Node: c.Node(), Model: i.Model, Prompt: joinArgs(rest), Remote: true, WorkDir: coderLocation(i.CoderShell), Learned: func() string {
			idx, e := c.Index(ctx)
			if e != nil {
				return "Shared memory unavailable"
			}
			return idx.Summary()
		}})
	}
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
	where := "Workbox /work"
	if b.HostShell {
		where = "Host shell · " + b.WorkDir
	}
	return tui.Run(ctx, b.Agent, tui.Options{
		Model: b.Model, Node: b.Agent.Node(), Auto: b.Auto, Shell: b.Shell, WorkDir: where,
		Prompt: strings.TrimSpace(strings.Join(rest, " ")),
		Draft:  b.Agent.DraftWorkflow,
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
	fmt.Fprintln(env.Stderr, "Raygent needs a model: any OpenAI-compatible endpoint, or Anthropic or Gemini directly.")
	fmt.Fprintln(env.Stderr, "  OpenAI      https://api.openai.com/v1      e.g. gpt-4.1-mini")
	fmt.Fprintln(env.Stderr, "  OpenRouter  https://openrouter.ai/api/v1   e.g. qwen/qwen3-coder")
	fmt.Fprintln(env.Stderr, "  Anthropic   https://api.anthropic.com       e.g. claude-opus-5-6")
	fmt.Fprintln(env.Stderr, "  Gemini      https://generativelanguage.googleapis.com   e.g. gemini-3.8-flash")
	fmt.Fprintln(env.Stderr, "  Ollama      http://127.0.0.1:11434/v1      e.g. qwen3-coder:30b")
	url := ask("Endpoint", "https://api.openai.com/v1")
	def := "gpt-4.1-mini"
	switch {
	case strings.Contains(url, "openrouter"):
		def = "qwen/qwen3-coder"
	case config.NativeProvider(url) == config.ProviderAnthropic:
		def = "claude-opus-5-6"
	case config.NativeProvider(url) == config.ProviderGoogle:
		def = "gemini-3.8-flash"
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

func coderLocation(mode string) string {
	switch mode {
	case "workbox":
		return "Workbox /work"
	case "host", "host-auto":
		return "Host shell · runner account access"
	default:
		return "Runner access unverified"
	}
}
