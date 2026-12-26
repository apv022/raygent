package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sandbox"
)

// pwdMarker ends every shell call's output with the final working directory, so
// the core can remember it for the session (spec section 4: each call is a new
// process, but the working directory carries over). It is stripped before the
// model sees the output.
const pwdMarker = "\x1eRAYGENT_PWD="

// shellTool runs a command in the sandbox.
type shellTool struct{ cfg Config }

func (t *shellTool) Def() llm.Tool {
	if _, ok := t.cfg.Sandbox.(*runner.Projects); ok {
		return projectShellDef()
	}
	return llm.Tool{
		Name:        "shell",
		Description: "Run a command with /bin/sh in a fresh sandbox. The working directory carries over; nothing else does.",
		Parameters: schema(map[string]any{
			"command": str("Shell command"),
			"timeout": integer("Seconds; default 120"),
		}, "command"),
	}
}

// The typed decoder has already checked JSON syntax. Reject duplicate keys
// instead of letting a later default hide an earlier operation.
func shellObject(raw string) map[string]json.RawMessage {
	dec := json.NewDecoder(strings.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		var v json.RawMessage
		if err != nil || !ok || fields[key] != nil || dec.Decode(&v) != nil {
			return nil
		}
		fields[key] = v
	}
	return fields
}

// Some Responses models fill every optional field with a schema default.
// Accept only the observed, completely inert read placeholder. Inspect the
// original JSON so duplicate, unknown or null fields cannot hide a real edit.
func emptyProjectRead(raw json.RawMessage) bool {
	f := shellObject(string(raw))
	var region bytes.Buffer
	return len(f) == 8 && string(f["action"]) == `"read"` && string(f["path"]) == `""` &&
		string(f["new"]) == `""` && string(f["old"]) == `""` && string(f["revision"]) == `""` &&
		string(f["start"]) == "0" && string(f["count"]) == "0" &&
		json.Compact(&region, f["region"]) == nil && region.String() == "[0,0,0,0]"
}

func (t *shellTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct {
		File *struct {
			fileRequest
			Replacement *string `json:"new"`
			Rect        []int   `json:"region"`
		} `json:"file"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	fields := shellObject(args)
	if fields == nil {
		return nil, errors.New("send a single shell object without duplicate fields")
	}
	for name := range fields {
		if name != "command" && name != "file" && name != "timeout" {
			return nil, errors.New("unknown shell field. Send just command and optional timeout, or a project file operation")
		}
	}
	_, project := t.cfg.Sandbox.(*runner.Projects)
	if project && a.File != nil && strings.TrimSpace(a.Command) != "" && emptyProjectRead(fields["file"]) {
		a.File = nil
	}
	if a.File != nil {
		if !project {
			return nil, errors.New("file requires a dedicated project shell")
		}
		if a.Command != "" || a.Timeout != 0 {
			return nil, errors.New(`choose one operation. For a command omit file, e.g. {"command":"pwd"}. For a file omit command and timeout, e.g. {"file":{"action":"read","path":"README.md"}}. Nothing ran`)
		}
		if a.File.Replacement != nil {
			a.File.New = *a.File.Replacement
		} else if a.File.Action == "preview" {
			return nil, errors.New("preview requires explicit new text, empty string deletes the match")
		}
		if a.File.Rect != nil {
			if len(a.File.Rect) != 4 || a.File.Rect[2] <= 0 || a.File.Rect[3] <= 0 {
				return nil, errors.New("region needs x,y,width,height")
			}
			copy(a.File.Region[:], a.File.Rect)
		}
		return t.file(s, a.File.fileRequest)
	}
	if strings.TrimSpace(a.Command) == "" {
		return nil, errors.New("command is empty")
	}
	timeout := t.cfg.ShellTimeout
	if a.Timeout > 0 {
		timeout = min(timeout*5, secondsDur(a.Timeout)) // the model may extend, within reason
	}
	effect := ClassifyShell(a.Command)
	if Outbound(a.Command) {
		effect = EffectExternal
	}
	return &Prepared{
		Effect: effect,
		Rule:   rules.Call{Tool: "shell"},
		Run: func(ctx context.Context) Result {
			res, err := t.cfg.Sandbox.Run(ctx, sandbox.Request{
				Command: wrapShell(a.Command),
				Dir:     s.ShellDir(),
				Timeout: timeout,
				Session: s.ID,
			})
			if err != nil {
				return errorf("sandbox: %v", err)
			}
			out, dir := splitPwd(string(res.Output))
			if dir != "" {
				s.SetShellDir(dir)
			}
			return shellResult(out, res)
		},
	}, nil
}

// wrapShell appends a trailer that prints the final working directory and keeps
// the command's exit status. The newline before it ends any comment on the last line.
func wrapShell(cmd string) string {
	return cmd + "\n__rc=$?; printf '\\n" + `\036RAYGENT_PWD=%s\n' "$(pwd)"; exit $__rc`
}

// splitPwd removes the trailer and returns the output and the directory.
func splitPwd(out string) (string, string) {
	i := strings.LastIndex(out, pwdMarker)
	if i < 0 {
		return out, ""
	}
	dir := strings.TrimSpace(out[i+len(pwdMarker):])
	out = strings.TrimSuffix(out[:i], "\n")
	return out, dir
}

func shellResult(out string, res sandbox.Result) Result {
	var b strings.Builder
	b.WriteString(out)
	switch {
	case res.TimedOut:
		fmt.Fprintf(&b, "\n[timed out after %s]", res.Duration.Round(1e9))
	case res.ExitCode != 0:
		fmt.Fprintf(&b, "\n[exit code %d]", res.ExitCode)
	}
	if b.Len() == 0 {
		b.WriteString("(no output)")
	}
	return Result{Output: b.String(), IsError: res.TimedOut || res.ExitCode != 0}
}
