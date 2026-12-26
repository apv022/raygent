package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
)

// skillEditTool lets the owner manage skills by talking: fix one that proved wrong, switch it
// off, remove it, bring one in. Anything that makes a skill usable, or deletes one, is
// confirmed by the owner first.
type skillEditTool struct{ cfg Config }

type skillManager interface {
	EditSkill(context.Context, learn.SkillEdit) (learn.Skill, error)
	Act(name, action string, revision ...string) error
	Import(ctx context.Context, path string) (learn.Skill, error)
	List() ([]learn.Skill, []learn.Memory)
}

func (t *skillEditTool) Def() llm.Tool {
	return llm.Tool{Name: "skill_edit",
		Description: "Manage skills: update one whose steps proved wrong, list all, approve a pending one, disable, enable, remove, or import a SKILL.md folder from SolDrive.",
		Parameters: schema(map[string]any{
			"action":      map[string]any{"type": "string", "enum": []string{"list", "update", "approve", "disable", "enable", "remove", "import"}},
			"name":        str("skill name"),
			"description": str("update: new description"),
			"body":        str("update: the whole new Markdown body"),
			"path":        str("import: folder inside SolDrive"),
		}, "action")}
}

func (t *skillEditTool) Prepare(s *Session, args string) (*Prepared, error) {
	var a struct{ Action, Name, Description, Body, Path string }
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	p := &Prepared{NoRule: skillRule}
	m, ok := t.cfg.Skills.(skillManager)
	if !ok {
		return nil, errors.New("skills are unavailable until a model is set up")
	}
	find := func() (learn.Skill, error) {
		all, _ := m.List()
		for _, k := range all {
			if k.Name == strings.TrimSpace(a.Name) {
				return k, nil
			}
		}
		return learn.Skill{}, fmt.Errorf("no skill named %q", a.Name)
	}
	var skill learn.Skill
	var err error
	if a.Action != "list" && a.Action != "import" {
		if skill, err = find(); err != nil {
			return nil, err
		}
	}
	switch a.Action {
	case "list":
		p.Effect = EffectRead
		p.Run = func(context.Context) Result {
			all, _ := m.List()
			out := make([]map[string]any, 0, len(all))
			for _, k := range all {
				out = append(out, map[string]any{"name": k.Name, "description": k.Description, "state": k.State, "uses": k.Uses})
			}
			b, _ := json.Marshal(out)
			return Result{Output: string(b)}
		}
		return p, nil
	case "update":
		if strings.TrimSpace(a.Body+a.Description) == "" {
			return nil, errors.New("give the new body or description")
		}
	case "disable":
	case "approve", "enable":
		p.ConfirmOnce = fmt.Sprintf("Let later chats use the skill %q? It grants no permissions.\n%s", skill.Name, clip(skill.Body, 1500))
	case "remove":
		p.ConfirmOnce = fmt.Sprintf("Delete the skill %q for good?", skill.Name)
	case "import":
		if strings.TrimSpace(a.Path) == "" {
			return nil, errors.New("give the folder's path inside SolDrive")
		}
	default:
		return nil, errors.New("unknown skill action")
	}
	p.Run = func(ctx context.Context) Result {
		if (s.tainted() || s.untrustedSeen()) && a.Action != "disable" {
			return errorf("refused: this session has read untrusted content, so it can't change what later chats do. Use Memory & skills, or a new chat")
		}
		var err error
		out := map[string]any{"name": skill.Name}
		switch a.Action {
		case "update":
			skill, err = m.EditSkill(ctx, learn.SkillEdit{Name: skill.Name, Revision: skill.Revision, Description: a.Description, Body: a.Body})
			out["did"], out["note"] = "updated", "the older version is kept in skills-archive/history"
		case "import":
			skill, err = m.Import(ctx, a.Path)
			out = map[string]any{"did": "imported", "name": skill.Name, "files": skill.Files, "note": "pending: the owner approves it before any chat can use it"}
		default:
			err = m.Act(skill.Name, a.Action, skill.Revision)
			out["did"] = a.Action + "d"
		}
		if err != nil {
			return errorf("%v", err)
		}
		b, _ := json.Marshal(out)
		return Result{Output: string(b)}
	}
	return p, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
