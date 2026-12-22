package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
)

// coderTask deliberately accepts no target, path, grant or child ID. Its
// authority is the calling Chat. Proposals are inert, logged tool calls.
type coderTask struct{ a *Agent }

func (c coderTask) Def() llm.Tool {
	return llm.Tool{Name: "coder_task", Description: "Propose one background Coder task with name and brief. Owner reviews and selects a project in Chat before it runs. List/status show this Chat's linked session. Result adds recent tool counts only, never proof of tests or release. Cancel needs confirmation.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"action":{"type":"string","enum":["propose","list","status","result","cancel"]},"name":{"type":"string"},"brief":{"type":"string"}},"required":["action"]}`)}
}

func (c coderTask) Prepare(s *tools.Session, args string) (*tools.Prepared, error) {
	var in struct{ Action, Name, Brief string }
	dec := json.NewDecoder(strings.NewReader(args))
	dec.DisallowUnknownFields()
	if len(args) > 16384 || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid coder_task arguments")
	}
	parent := SessionID(s.ID)
	p := &tools.Prepared{Effect: tools.EffectRead, NoRule: "only this Chat's draft or scoped execution receipt"}
	switch in.Action {
	case "propose":
		if strings.TrimSpace(in.Name) == "" || strings.ContainsAny(in.Name, "\r\n") || len(in.Name) > 160 || strings.TrimSpace(in.Brief) == "" || len(in.Brief) > 7000 {
			return nil, errors.New("provide a short task name and standalone brief without secrets")
		}
		p.Run = func(context.Context) tools.Result {
			if c.a.linkedCoder(parent) != nil {
				return tools.Result{IsError: true, Output: "This Chat already has a Coder. Check its status."}
			}
			return tools.Result{Output: "Draft ready for owner review in Chat. Nothing started. Wait for approval before reporting progress."}
		}
	case "list", "status", "result":
		p.Run = func(context.Context) tools.Result {
			if in.Action == "result" {
				c.a.mu.Lock()
				child := c.a.linked[parent]
				c.a.mu.Unlock()
				if child != nil {
					return tools.Result{Output: child.executionSummary()}
				}
			} else if child := c.a.linkedCoder(parent); child != nil {
				b, _ := json.Marshal(map[string]any{"session": child.ID, "status": child.CoderStatus})
				return tools.Result{Output: string(b)}
			}
			return tools.Result{Output: "No Coder linked to this Chat."}
		}
	case "cancel":
		// Pin the task before asking. An approval must never cancel a subsequent
		// turn, even if the user has already resumed the same Coder session.
		c.a.mu.Lock()
		child := c.a.linked[parent]
		c.a.mu.Unlock()
		if child == nil {
			return nil, errors.New("no linked Coder")
		}
		child.mu.Lock()
		target := child.task
		child.mu.Unlock()
		if target == nil {
			return nil, errors.New("linked Coder is not running")
		}
		p = &tools.Prepared{ConfirmOnce: "Cancel the running Coder task linked to this Chat? Changes already made will remain.", Rule: rules.Call{Tool: "delegate", Node: c.a.node}, Effect: tools.EffectChange, Run: func(ctx context.Context) tools.Result {
			child.mu.Lock()
			defer child.mu.Unlock()
			if ctx.Err() != nil || child.task != target {
				return tools.Result{IsError: true, Output: "Task changed. No cancellation sent."}
			}
			target.cancel(ErrCanceled)
			return tools.Result{Output: "Cancellation requested. Check status for the outcome."}
		}}
	default:
		return nil, errors.New("unknown Coder action")
	}
	return p, nil
}

// Snapshot a bounded tail under the same lock as the lifecycle. Never
// classify tests using untrusted commands, output suffixes or model prose.
func (s *session) executionSummary() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.info.CoderStatus
	if s.info.State == StateConfirming {
		status = "confirming"
	}
	var results, failed, denied int
	var prompt int64
	for i := len(s.events) - 1; i >= max(0, len(s.events)-1024); i-- {
		e := s.events[i]
		if e.Type == EvUser {
			prompt = e.Seq
			break
		}
		switch e.Type {
		case EvToolDenied:
			denied++
		case EvToolResult:
			results++
			if e.Result == nil || e.Result.IsError || e.Result.Interrupted {
				failed++
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"session": s.info.ID, "status": status, "prompt_seq": prompt, "partial": prompt == 0, "tool_results": results, "errors_or_interruptions": failed, "denials": denied, "scope": "latest prompt, up to 1024 events. Tests and release unverified."})
	return string(b)
}
