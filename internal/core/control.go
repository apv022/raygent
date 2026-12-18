package core

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/config"
)

const entModel = "session_model"

type ChatResult struct {
	Current string   `json:"current,omitempty"`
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
	if op != "model" {
		return out, errors.New("unknown chat command")
	}
	m, err := a.models(config.RoleMain)
	if err != nil {
		return out, errors.New("current model unavailable on this runner")
	}
	valid := func(v string) bool {
		return !strings.Contains(v, "//") && !strings.HasPrefix(v, "sk-") && modelID.MatchString(v) && a.red.String(v) == v
	}
	var list []string
	if a.listModels != nil {
		list, err = a.listModels(ctx)
	}
	if err == nil {
		for _, v := range list {
			if valid(v) && !slices.Contains(out.Models, v) {
				out.Models = append(out.Models, v)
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
	s.lastInput = 0
	out.Current = name
	out.Changed = true
	return out, nil
}
