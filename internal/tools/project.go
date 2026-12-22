package tools

import (
	"encoding/json"
	"strings"
)

// ResolveRunProject expands an explicit reference before logging, approvals,
// repeat checks and dispatch. This is only a relative name, never authority.
// Missing references remain invalid so they cannot accidentally run in scratch.
func (s *Session) ResolveRunProject(args string) string {
	if s == nil {
		return args
	}
	var a map[string]json.RawMessage
	var project string
	if json.Unmarshal([]byte(args), &a) != nil || json.Unmarshal(a["project"], &project) != nil || project != "@last" {
		return args
	}
	s.mu.Lock()
	last := s.lastProject
	s.mu.Unlock()
	if last == "" {
		return args
	}
	a["project"], _ = json.Marshal(last)
	b, _ := json.Marshal(a)
	return string(b)
}

func (s *Session) rememberProject(project string) {
	if s == nil || project == "" {
		return
	}
	s.mu.Lock()
	s.lastProject = strings.Trim(strings.TrimSpace(project), "/")
	s.mu.Unlock()
}
