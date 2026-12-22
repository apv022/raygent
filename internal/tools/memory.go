package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

type memoryTool struct{ l *learn.Learner }

func (t *memoryTool) Def() llm.Tool {
	return llm.Tool{Name: "memory", Description: "Owner facts only. Search by keyword, read by slug. Upsert replaces entire subject. Read first for revision. No secrets.", Parameters: schema(map[string]any{
		"action":   str("search/read/upsert/forget"),
		"subject":  str("keyword or slug"),
		"revision": str("existing only"),
		"text":     str("one line"),
	}, "action", "subject")}
}
func (t *memoryTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct{ Action, Subject, Text, Revision string }
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if len(a.Subject) > 128 || strings.TrimSpace(a.Subject) == "" || strings.ContainsAny(a.Subject, "/\\") || a.Subject == ".." || learn.Sensitive(args) {
		return nil, errors.New("invalid memory request")
	}
	p := &Prepared{Effect: EffectRead, Rule: rules.Call{Tool: "read", Path: filepath.Join(t.l.Dir, "memory")}}
	if a.Action != "search" {
		p.Rule.Path = filepath.Join(p.Rule.Path, a.Subject+".md")
	}
	switch a.Action {
	case "search", "read":
	case "upsert", "forget":
		p.Rule.Tool = "write"
		p.Effect = EffectChange
		p.ConfirmOnce = "Replace the entire shared memory subject? Review the fact first."
		if a.Action == "forget" {
			p.ConfirmOnce = "Delete this entire shared memory subject on synced devices?"
		}
	default:
		return nil, errors.New("unknown memory action")
	}
	p.Run = func(ctx context.Context) Result {
		if s.tainted() || s.untrustedSeen() {
			return errorf("memory unavailable after untrusted input")
		}
		var v any
		var err error
		switch a.Action {
		case "search":
			if s == nil || s.CanRecall == nil {
				return errorf("memory search unavailable here")
			}
			v = t.l.SearchMemory(ctx, strings.ToLower(strings.TrimSpace(a.Subject)), s.CanRecall)
		case "read":
			v, err = t.l.Subject(a.Subject)
			if os.IsNotExist(err) {
				return Result{Output: "No such memory subject here. Ask for missing facts."}
			}
		default:
			err = t.l.EditSubject(ctx, a.Subject, a.Revision, a.Text, a.Action == "forget")
			v = "memory " + a.Action + " complete"
		}
		if err != nil {
			if _, ok := err.(*os.PathError); ok {
				return errorf("memory unavailable on this runner")
			}
			return errorf("%v", err)
		}
		b, _ := json.Marshal(v)
		return Result{Output: string(b)}
	}
	return p, nil
}
