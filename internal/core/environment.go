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
	var b strings.Builder
	fmt.Fprintf(&b, "## Where you are (checked %s)\n", a.now().Format("2006-01-02 15:04 MST"))
	fmt.Fprintf(&b, "Device: %s, one of the owner's own. Your tools run on it, and work continues there when the owner closes this chat.\n", oneLine(a.node, 60))
	if has["shell"] {
		b.WriteString("Commands run on Host (the device itself) or in Podman (a container), at an access level. The owner chooses both and can change them; the newest runner state says what holds.\n")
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
