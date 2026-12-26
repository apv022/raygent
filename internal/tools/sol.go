package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

// maxSolOutput bounds what a sol command may print into memory.
const maxSolOutput = 4 << 20

// solTool runs the Sol CLI from an argument list, never through a shell, so the
// arguments the rules match are exactly the arguments sol receives.
type solTool struct{ cfg Config }

func (t *solTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "sol",
		Description: "Run the sol command for its own status, e.g. [\"status\"] or [\"service\",\"list\"]. For apps use sol_find and sol_do.",
		Parameters: schema(map[string]any{
			"args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Arguments after sol"},
		}, "args"),
	}
}

func (t *solTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a struct {
		Args []string `json:"args"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if len(a.Args) == 0 {
		return nil, errors.New("args is empty")
	}
	if why := ownerOnly(a.Args); why != "" {
		return nil, errors.New(why + " Nothing was run.")
	}
	cmd := append([]string(nil), a.Args...)
	return &Prepared{
		Rule: rules.Call{Tool: "sol", Cmd: cmd},
		Run:  func(ctx context.Context) Result { return t.run(ctx, cmd) },
	}, nil
}

// ownerOnly says why a sol command is not the agent's to run, "" when it is. The sol command acts
// as the owner, so through it Raygent could answer its own approval requests, give itself keys
// or skip an app's own approval. Those stay with the owner, whatever the rules allow.
func ownerOnly(args []string) string {
	var words []string // without flags, which sol takes in any place
	help := false
	for _, a := range args {
		if a == "-h" || a == "-help" || a == "--help" {
			help = true
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	if len(words) == 0 || strings.HasPrefix(args[0], "-") {
		return "Start with the sol command's name, such as status."
	}
	if help {
		return ""
	}
	plain := func(ok ...string) bool { // nothing after the command but these
		return len(words) == 1 || slices.Contains(ok, words[1])
	}
	switch words[0] {
	case "do":
		return "Run app actions with sol_do, which asks the owner where an app wants that."
	case "inbox":
		if !plain() {
			return "Only the owner answers the Sol Inbox."
		}
	case "agent":
		if !plain("list") {
			return "Only the owner makes, renews or revokes agent keys."
		}
	case "app", "init", "pair", "invite", "restore", "backup", "reset", "recover-history", "anchor", "network-install", "network-setup", "run", "start", "stop", "restart":
		if words[0] == "anchor" && len(words) > 1 && words[1] == "status" {
			return ""
		}
		return "Setting up, pairing, installing and stopping Sol are the owner's to do. Tell them the command."
	case "people":
		if !plain() {
			return "Only the owner changes how contacts reach them."
		}
	case "open":
		return "That makes a signed-in link for the owner's browser. Ask them to open the app in Sol."
	}
	return ""
}

func (t *solTool) run(ctx context.Context, args []string) Result {
	bin := t.cfg.SolPath
	if bin == "" {
		p, err := exec.LookPath("sol")
		if err != nil {
			return errorf("sol is not installed on this node")
		}
		bin = p
	}
	ctx, cancel := context.WithTimeout(ctx, t.cfg.SolTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, bin, args...)
	out := &capWriter{max: maxSolOutput}
	c.Stdout, c.Stderr = out, out
	// A grandchild holding the pipes open must not keep the call alive after a kill.
	c.WaitDelay = 2 * time.Second
	err := c.Run()
	res := Result{Output: out.String()}
	var ee *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		res.Output += fmt.Sprintf("\n[timed out after %s]", t.cfg.SolTimeout)
		res.IsError = true
	case errors.As(err, &ee):
		res.Output += fmt.Sprintf("\n[exit code %d]", ee.ExitCode())
		res.IsError = true
	case err != nil:
		return errorf("sol: %v", err)
	}
	if res.Output == "" {
		res.Output = "(no output)"
	}
	return res
}

// capWriter keeps the first max bytes and counts the rest.
type capWriter struct {
	buf     bytes.Buffer
	max     int
	dropped int
}

func (w *capWriter) Write(p []byte) (int, error) {
	room := w.max - w.buf.Len()
	if room >= len(p) {
		w.buf.Write(p)
	} else {
		if room > 0 {
			w.buf.Write(p[:room])
		}
		w.dropped += len(p) - max(room, 0)
	}
	return len(p), nil
}

func (w *capWriter) String() string {
	if w.dropped > 0 {
		return w.buf.String() + fmt.Sprintf("\n[%d more bytes dropped]", w.dropped)
	}
	return w.buf.String()
}

func secondsDur(n int) time.Duration { return time.Duration(n) * time.Second }
