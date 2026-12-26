package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/tools"
)

// envWait is the most a new session waits for facts about its surroundings. What is not known
// by then is left out and can be looked up later with sol_find: a slow Sol or Podman never
// holds up a turn.
const envWait = 1500 * time.Millisecond

type envProjectKey struct{}

// WithEnvProject names the Coder project a session's prompt describes.
func WithEnvProject(ctx context.Context, project string) context.Context {
	return context.WithValue(ctx, envProjectKey{}, project)
}

// environmentPrompt describes where a session runs: the runner, what its shell sees, the access
// level, and the owner's Sol. Everything in it was read a moment ago from the runner and from
// Sol. It names no key, token, id or hidden folder.
func (a *Agent) environmentPrompt(ctx context.Context, m Mode, ts []tools.Tool) string {
	has := map[string]bool{}
	for _, t := range ts {
		has[t.Def().Name] = true
	}
	if len(has) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, envWait)
	defer cancel()
	box := make(chan *AccessState, 1)
	if m == ModeChat && a.access != nil {
		go func() { // Podman may be slow to answer; the prompt does not wait for it
			st, err := a.ChatAccess(ctx)
			if err != nil {
				box <- nil
				return
			}
			box <- &st
		}()
	} else {
		box <- nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Where you are (checked %s)\n", a.now().Format("2006-01-02 15:04 MST"))
	fmt.Fprintf(&b, "Runner: %s. Your tools run on it, and work continues there when the owner closes this chat.\n", oneLine(a.node, 60))
	var st *AccessState
	select {
	case st = <-box:
	case <-ctx.Done():
	}
	if m == ModeChat {
		chatMounts(&b, st, has["shell"])
	} else {
		a.coderMounts(&b, ctx, has["shell"])
	}
	if !has["sol_find"] {
		return b.String()
	}
	link, ok := a.toolCfg.Sol.(tools.SolApps)
	if !ok {
		return b.String()
	}
	env, ok := link.Env(ctx)
	if !ok {
		b.WriteString("Sol has not answered yet, so its apps, devices and people are not listed here. Ask sol_find when you need them.\n")
		return a.red.String(b.String())
	}
	b.WriteString("\n### The owner's Sol\n" + env.Overview() + "\n")
	b.WriteString("Use these apps yourself: find an action with sol_find, run it with sol_do, and give items for many at once. Say an app or device cannot be reached only after sol_find says so.\n")
	return a.red.String(b.String())
}

func chatMounts(b *strings.Builder, st *AccessState, shell bool) {
	if st == nil {
		if shell {
			b.WriteString("Shell and files: the Workbox, with the folder it may use at /work.\n")
		}
		return
	}
	if shell {
		where := "a folder on this runner"
		if st.RootKind == "soldrive" {
			where = "the owner's SolDrive (synced to their devices)"
		}
		switch {
		case st.Mode == AccessOff:
			b.WriteString("Files and shell: the owner turned them off for Chat on this runner.\n")
		case st.Reason != "":
			fmt.Fprintf(b, "Files and shell: not working now (%s).\n", oneLine(st.Reason, 200))
		default:
			fmt.Fprintf(b, "Shell and files: /work is %s; /scratch is private to this runner.", where)
			if !st.Network {
				b.WriteString(" The shell has no internet and no sol command.")
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(b, "Access level now: %s. %s\n", st.Label, map[AccessMode]string{
		AccessAsk:     "Every call waits for the owner.",
		AccessChanges: "Reads run at once, changes wait for the owner.",
		AccessFull:    "Reads and changes run at once, reaching other people waits for the owner.",
		AccessOff:     "Other tools: reads run at once, changes wait for the owner.",
	}[st.Mode])
}

func (a *Agent) coderMounts(b *strings.Builder, ctx context.Context, shell bool) {
	project, _ := ctx.Value(envProjectKey{}).(string)
	if _, box := a.toolCfg.Sandbox.(projectSandbox); box && shell {
		if project != "" {
			fmt.Fprintf(b, "Project: %s on the runner, at /work in your shell. Nothing else of the runner is mounted.\n", oneLine(project, 200))
		} else {
			b.WriteString("Project: the one the owner chose, at /work in your shell. Nothing else of the runner is mounted.\n")
		}
	}
}
