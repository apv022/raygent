package learn

import (
	"context"
	"os"
	"time"
)

type MemoryMatch struct {
	Subject  string `json:"subject"`
	Modified string `json:"modified"`
	Excerpt  string `json:"excerpt"`
	Basis    string `json:"basis,omitempty"` // stated by the owner, or inferred
	Date     string `json:"date,omitempty"`
	Source   string `json:"source,omitempty"`
}

// SearchMemory returns the remembered facts that match q best. Modified is the file date.
func (l *Learner) SearchMemory(ctx context.Context, q string, allow func(string) bool) []MemoryMatch {
	hits := []MemoryMatch{}
	for _, f := range l.relevant(ctx, q, allow) {
		if len(hits) == 8 {
			break
		}
		m := MemoryMatch{Subject: f.Subject, Excerpt: f.Text, Basis: f.Basis, Date: f.Date, Source: f.Source}
		if f.Closed {
			m.Excerpt += " (closed)"
		}
		if r := []rune(m.Excerpt); len(r) > 600 {
			m.Excerpt = string(r[:600]) + "…"
		}
		if st, err := os.Stat(l.path("memory", f.Subject+".md")); err == nil {
			m.Modified = st.ModTime().UTC().Format(time.RFC3339)
		}
		hits = append(hits, m)
	}
	return hits
}
