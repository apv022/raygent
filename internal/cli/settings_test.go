package cli

import (
	"strings"
	"testing"
)

func TestCleanAgentName(t *testing.T) {
	for in, want := range map[string]string{"  Juno ": "Juno", "": "", "Ray 🌞": "Ray 🌞"} {
		if got, err := CleanAgentName(in); err != nil || got != want {
			t.Errorf("CleanAgentName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{strings.Repeat("a", 41), "line\nbreak"} {
		if _, err := CleanAgentName(bad); err == nil {
			t.Errorf("CleanAgentName(%q) accepted", bad)
		}
	}
}
