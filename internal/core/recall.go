package core

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/tools"
)

// Search the redacted event stream, not the model's compacted context.
// The owning runner is the visibility boundary. Never open logs or an index.
func (a *Agent) recall(ctx context.Context, caller *session, query string) []tools.ChatMatch {
	hits := []tools.ChatMatch{}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(strings.TrimSpace(query)))
	if err != nil {
		return hits
	}
	list, _ := a.Sessions(ctx)
	left, events, chats := 2<<20, 20000, 100
	for _, info := range list {
		if ctx.Err() != nil || left <= 0 || events <= 0 || chats == 0 || len(hits) >= 6 {
			break
		}
		if info.ID == caller.info.ID || info.Owner != a.node || info.Mode != ModeChat || info.Parent != "" || info.Origin != OriginClient || info.Archived || info.Tainted || info.State != StateIdle || !slices.Contains(info.Grants, tools.GrantSkills) {
			continue
		}
		chats--
		s, err := a.get(info.ID)
		if err != nil {
			continue
		}
		s.mu.Lock()
		if s.deleting || s.task != nil || s.info.Archived || s.info.Tainted || s.term != 1 || !slices.Contains(s.info.Grants, tools.GrantSkills) {
			s.mu.Unlock()
			continue
		}
		history := s.events
		s.mu.Unlock()
		if !caller.tsess.CanRecall(logPath(a.state, info.ID, a.node, 1)) {
			continue
		}
		// Limit a single conversation's share so a long thread cannot hide all others.
		budget := 256 << 10
		for i := len(history) - 1; i >= 0 && i >= len(history)-4000 && events > 0 && budget > 0 && left > 0 && len(hits) < 6; i-- {
			events--
			e := history[i]
			if e.Type != EvUser && e.Type != EvDone || len(e.Text) > 65536 || e.Time.IsZero() {
				continue
			}
			budget -= len(e.Text)
			left -= len(e.Text)
			loc := pattern.FindStringIndex(e.Text)
			if loc == nil || learn.Sensitive(e.Text) || a.red.String(e.Text) != e.Text {
				continue
			}
			start, end := max(0, loc[0]-100), min(len(e.Text), loc[1]+140)
			for start > 0 && !utf8.RuneStart(e.Text[start]) {
				start--
			}
			role := "owner"
			if e.Type == EvDone {
				role = "assistant"
			}
			hits = append(hits, tools.ChatMatch{Session: string(info.ID), Date: e.Time.UTC().Format(time.RFC3339), Role: role, Excerpt: strings.ToValidUTF8(e.Text[start:end], "")})
		}
	}
	return hits
}
