package learn

import (
	"regexp"
	"strings"

	"github.com/apv022/raygent/internal/redact"
)

var private = regexp.MustCompile(`(?i)ssh_auth_sock|/\.ssh/(?:id_|agent)|\bagent\.[0-9]+\b|\b(?:access[_-]?token|refresh[_-]?token|provider[_-]?token|token|authorization|password|api[_-]?key|client[_-]?secret)["']?\s*[:=]\s*\S+|://[^/\s]+:[^/\s]+@|\bbearer\s+\S+`)
var patterns redact.Redactor

// Sensitive flags likely credentials and references to private key material.
func Sensitive(s string) bool {
	return private.MatchString(s) || secretLike.MatchString(s) || patterns.String(s) != s || strings.Contains(s, redact.Marker)
}
func (l *Learner) sensitive(s string) bool {
	return Sensitive(s) || l.Redactor != nil && l.Redactor.String(s) != s
}
