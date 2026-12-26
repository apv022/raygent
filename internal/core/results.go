package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

// result_read gives back a tool result that was cut or shortened. Every result is in the
// session's log, and one too long for the model is saved whole beside it, so nothing the
// agent has seen is ever gone. It reads only this session's own results.
type resultTool struct {
	a *Agent
	s *session
}

func (resultTool) Def() llm.Tool {
	return llm.Tool{Name: "result_read", Description: "Read an earlier tool result of this chat again, by its call id: a range of lines, or only the lines matching a pattern. Use it for results marked cut or shortened instead of running the command again.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"call_id":{"type":"string"},"offset":{"type":"integer","description":"First line, from 1. Negative counts from the end"},"limit":{"type":"integer","description":"Lines, default 400"},"grep":{"type":"string","description":"Regular expression; returns matching lines with their numbers"}},"required":["call_id"]}`)}
}

func (r resultTool) Prepare(_ *tools.Session, args string) (*tools.Prepared, error) {
	var in struct {
		CallID        string `json:"call_id"`
		Offset, Limit int
		Grep          string
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, fmt.Errorf("arguments are not valid: %w", err)
	}
	if in.CallID == "" {
		return nil, errors.New("call_id is required")
	}
	var re *regexp.Regexp
	if in.Grep != "" {
		var err error
		if re, err = regexp.Compile(in.Grep); err != nil {
			return nil, err
		}
	}
	return &tools.Prepared{Effect: tools.EffectRead, NoRule: "this chat's own results", Run: func(context.Context) tools.Result {
		text, ok := r.a.fullResult(r.s, in.CallID)
		if !ok {
			return tools.Result{IsError: true, Output: "no result with call id " + in.CallID + " in this chat"}
		}
		lines := strings.Split(text, "\n")
		limit := in.Limit
		if limit <= 0 || limit > maxOutputLines {
			limit = 400
		}
		var b strings.Builder
		if re != nil {
			n := 0
			for i, l := range lines {
				if re.MatchString(l) {
					if n++; n > limit {
						fmt.Fprintf(&b, "[more matches; narrow the pattern or raise limit]\n")
						break
					}
					fmt.Fprintf(&b, "%d: %s\n", i+1, cutText(l, 2000))
				}
			}
			if n == 0 {
				return tools.Result{Output: fmt.Sprintf("no match in %d lines", len(lines))}
			}
			return tools.Result{Output: b.String()}
		}
		from := max(in.Offset-1, 0)
		if in.Offset < 0 {
			from = max(len(lines)+in.Offset, 0)
		}
		if from >= len(lines) {
			return tools.Result{IsError: true, Output: fmt.Sprintf("the result has only %d lines", len(lines))}
		}
		to := from
		for to < len(lines) && to < from+limit && b.Len() < maxOutputBytes-4096 {
			b.WriteString(cutText(lines[to], 4000) + "\n")
			to++
		}
		if from > 0 || to < len(lines) {
			fmt.Fprintf(&b, "[lines %d to %d of %d]", from+1, to, len(lines))
		}
		return tools.Result{Output: b.String()}
	}}, nil
}

// fullResult is the whole text of a call's result: the saved file when it was cut, else what
// the log holds.
func (a *Agent) fullResult(s *session, id string) (string, bool) {
	s.mu.Lock()
	var found *ToolResult
	for i := len(s.events) - 1; i >= 0 && found == nil; i-- {
		if e := s.events[i]; e.Type == EvToolResult && e.Call != nil && e.Call.ID == id {
			found = e.Result
		}
	}
	s.mu.Unlock()
	if found == nil {
		return "", false
	}
	if found.Truncated {
		if b, err := os.ReadFile(a.outputPath(s.info.ID, id)); err == nil {
			return string(b), true
		}
		if b, err := os.ReadFile(filepath.Join(a.state, "workspace", ".outputs", safeName(id))); err == nil {
			return string(b), true
		}
	}
	return found.Output, true
}

// outputPath is where the full text of a cut result is kept, with the session's log.
func (a *Agent) outputPath(id SessionID, call string) string {
	return filepath.Join(a.state, "sessions", string(id), "outputs", safeName(call))
}
