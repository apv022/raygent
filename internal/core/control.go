package core

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

const entModel = "session_model"
const entEffort = "session_effort"

type effortChoice struct {
	Model string `json:"model"`
	Scope string `json:"scope"`
	Value string `json:"value"`
}

func (s *session) setReasoningEffort(choice *effortChoice) {
	s.effort = choice
	s.info.ReasoningEffort = ""
	if choice != nil {
		s.info.ReasoningEffort = choice.Value
	}
}

func (m Model) allowsEffort(model, value string) bool {
	if client, ok := m.Client.(interface{ AllowsReasoningEffort(string, string) bool }); ok {
		return client.AllowsReasoningEffort(model, value)
	}
	return true
}

type ChatResult struct {
	Current string   `json:"current,omitempty"`
	Effort  string   `json:"effort,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	Models  []string `json:"models,omitempty"`
	Notice  string   `json:"notice,omitempty"`
	Changed bool     `json:"changed,omitempty"`
}

type ChatController interface {
	ChatControl(context.Context, SessionID, string, string) (ChatResult, error)
}

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9./:_+-]{0,199}$`)

func (a *Agent) ChatControl(ctx context.Context, id SessionID, op, name string) (ChatResult, error) {
	var out ChatResult
	s, err := a.owned(id)
	if err != nil {
		return out, err
	}
	if op == "compress" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.task != nil {
			return out, errors.New("finish the active turn or answer its pending approval before compressing")
		}
		out.Changed, err = a.compressLocked(s)
		if err != nil {
			return out, errors.New("could not save compressed context")
		}
		out.Notice = "Nothing to compress. Recent context is already compact."
		if out.Changed {
			out.Notice = "Context compressed. Original chat history retained."
		}
		return out, nil
	}
	if op != "model" && op != "effort" {
		return out, errors.New("unknown chat command")
	}
	m, err := a.models(config.RoleMain)
	if err != nil {
		return out, errors.New("current model unavailable on this runner")
	}
	valid := func(v string) bool {
		return !strings.Contains(v, "//") && !strings.HasPrefix(v, "sk-") && modelID.MatchString(v) && a.red.String(v) == v
	}
	var choices []llm.ModelChoice
	if a.modelMenu != nil {
		choices, err = a.modelMenu(ctx)
	} else if a.listModels != nil {
		var list []string
		list, err = a.listModels(ctx)
		for _, v := range list {
			choices = append(choices, llm.ModelChoice{ID: v})
		}
	}
	efforts := map[string][]string{}
	if err == nil {
		for _, choice := range choices {
			v := choice.ID
			if valid(v) && !slices.Contains(out.Models, v) {
				out.Models = append(out.Models, v)
				efforts[v] = slices.DeleteFunc(choice.ReasoningLevels(), func(e string) bool { return !m.allowsEffort(v, e) })
				if len(out.Models) >= 1000 {
					break
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out.Current = s.info.ModelOverride
	if out.Current == "" {
		out.Current = m.Name
	}
	if !valid(out.Current) {
		out.Current = "unavailable"
	}
	out.Efforts = efforts[out.Current]
	if s.effort != nil && s.effort.Model == out.Current && s.effort.Scope == m.EffortScope && slices.Contains(out.Efforts, s.effort.Value) {
		out.Effort = s.effort.Value
	}
	if op == "effort" {
		model, value, ok := strings.Cut(name, " ")
		if !ok || model != out.Current || !valid(model) || (value != "default" && !slices.Contains(out.Efforts, value)) {
			return ChatResult{}, errors.New("reasoning effort is unavailable for this model; reopen the model picker")
		}
		if s.task != nil {
			return ChatResult{}, errors.New("finish the active turn or answer its pending approval before changing reasoning effort")
		}
		var choice *effortChoice
		if value != "default" {
			choice = &effortChoice{Model: model, Scope: m.EffortScope, Value: value}
		}
		if err := a.writeEntry(s, entry{Type: entEffort, Effort: choice}); err != nil {
			return ChatResult{}, errors.New("could not save this chat’s reasoning effort")
		}
		s.setReasoningEffort(choice)
		out.Effort, out.Changed = s.info.ReasoningEffort, true
		return out, nil
	}
	if len(out.Models) == 0 {
		out.Notice = "The runner could not list available models. Check its provider settings."
	}
	if name == "" {
		if len(out.Models) > 0 && !slices.Contains(out.Models, out.Current) {
			out.Notice = "The current model is no longer listed. Choose an available model."
		}
		return out, nil
	}
	if !slices.Contains(out.Models, name) {
		return ChatResult{}, errors.New("model unavailable on this runner. Use /model to see available choices")
	}
	if name == out.Current {
		return out, nil
	}
	if s.task != nil {
		return ChatResult{}, errors.New("finish the active turn or answer its pending approval before switching models")
	}
	selected := name
	if name == m.Name {
		selected = ""
	}
	if err := a.writeEntry(s, entry{Type: entModel, Text: selected}); err != nil {
		return ChatResult{}, errors.New("could not save this chat’s model")
	}
	s.info.ModelOverride = selected
	s.setReasoningEffort(nil)
	out.Effort, out.Efforts = "", efforts[name]
	s.lastInput = 0
	out.Current = name
	out.Changed = true
	return out, nil
}
