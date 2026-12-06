// Package redact removes secrets from text before it is written anywhere that syncs.
//
// Exact values the core holds are replaced reliably. Common token formats are
// replaced by pattern, which is best effort. Redaction protects logs; it is not a
// security boundary (spec section 10).
package redact

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Marker replaces every redacted value.
const Marker = "[redacted]"

// minExact is the shortest value redacted by exact match. Shorter values would
// match ordinary text far too often to be useful.
const minExact = 8

var patterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), Marker},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`), Marker},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`), Marker},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), Marker},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), Marker},
	{regexp.MustCompile(`\bxox[a-z]-[A-Za-z0-9\-]{10,}`), Marker},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), Marker},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.eyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}`), Marker},
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=\-]{8,}`), "${1}" + Marker},
	{regexp.MustCompile(`(?i)(authorization:[ \t]*)[^\r\n]+`), "${1}" + Marker},
}

// Redactor replaces known secret values and secret-like patterns.
// The zero value redacts patterns only. It is safe for concurrent use.
type Redactor struct {
	mu       sync.RWMutex
	replacer *strings.Replacer
	values   map[string]struct{}
}

// New returns a Redactor that also replaces the given exact values.
func New(values ...string) *Redactor {
	r := &Redactor{}
	r.Add(values...)
	return r
}

// Add registers more exact values to redact. Values shorter than 8 bytes are ignored.
func (r *Redactor) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]struct{})
	}
	for _, v := range values {
		if len(v) >= minExact {
			r.values[v] = struct{}{}
		}
	}
	// Longest first, so a secret that contains another is replaced whole.
	vals := make([]string, 0, len(r.values))
	for v := range r.values {
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	pairs := make([]string, 0, 2*len(vals))
	for _, v := range vals {
		pairs = append(pairs, v, Marker)
	}
	r.replacer = strings.NewReplacer(pairs...)
}

// String returns s with every known value and secret-like pattern replaced.
func (r *Redactor) String(s string) string {
	if r != nil {
		r.mu.RLock()
		rep := r.replacer
		r.mu.RUnlock()
		if rep != nil {
			s = rep.Replace(s)
		}
	}
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}
