package cli

import (
	"encoding/base64"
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

func TestCleanAgentIcon(t *testing.T) {
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nrest"))
	if got, err := CleanAgentIcon(" " + png + " "); err != nil || got != png {
		t.Fatalf("CleanAgentIcon(png) = %q, %v", got, err)
	}
	if got, err := CleanAgentIcon(""); err != nil || got != "" {
		t.Fatalf("empty: %q, %v", got, err)
	}
	big := "data:image/png;base64," + base64.StdEncoding.EncodeToString(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, MaxAgentIcon)...))
	for name, bad := range map[string]string{
		"svg":       "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)>")),
		"not png":   "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("GIF89a")),
		"bad b64":   "data:image/png;base64,***",
		"too large": big,
		"url":       "https://example.com/a.png",
	} {
		if _, err := CleanAgentIcon(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
