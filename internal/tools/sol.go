package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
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
		Description: "Run a Sol CLI command, e.g. [\"drive\",\"ls\"].",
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
	cmd := append([]string(nil), a.Args...)
	return &Prepared{
		Rule: rules.Call{Tool: "sol", Cmd: cmd},
		Run:  func(ctx context.Context) Result { return t.run(ctx, cmd) },
	}, nil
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
