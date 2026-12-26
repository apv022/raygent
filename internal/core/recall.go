package core

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/tools"
)

// Search of past chats. It reads the redacted event stream, not the model's compacted
// context, on the runner that owns the chats. There is no index file: a bounded number of
// recent messages is scored word by word when asked.

const (
	recallHits    = 6
	recallPerChat = 2 // while other chats match too
	excerptBytes  = 240
)

type recallCandidate struct {
	chat  string
	title string
	event Event
}

func (a *Agent) recall(ctx context.Context, caller *session, query string) []tools.ChatMatch {
	var found []recallCandidate
	list, _ := a.Sessions(ctx)
	left, events, chats := 2<<20, 20000, 100
	for _, info := range list {
		if ctx.Err() != nil || left <= 0 || events <= 0 || chats == 0 {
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
		for i := len(history) - 1; i >= 0 && i >= len(history)-4000 && events > 0 && budget > 0 && left > 0; i-- {
			events--
			e := history[i]
			if e.Type != EvUser && e.Type != EvDone || len(e.Text) > 65536 || e.Time.IsZero() {
				continue
			}
			budget -= len(e.Text)
			left -= len(e.Text)
			found = append(found, recallCandidate{string(info.ID), info.Title, e})
		}
	}
	return a.rankRecall(query, found)
}

// rankRecall scores the messages, the chat's title included, prefers recent ones and does not
// let one chat take every place.
func (a *Agent) rankRecall(query string, found []recallCandidate) []tools.ChatMatch {
	hits := []tools.ChatMatch{}
	q := learn.Terms(query)
	phrase := strings.ToLower(strings.Join(strings.Fields(query), " "))
	docs := make([][]string, len(found))
	for i, c := range found {
		docs[i] = learn.Terms(c.event.Text)
	}
	score := learn.Rank(q, docs)
	now := a.now()
	order := []int{}
	for i, c := range found {
		literal := strings.Contains(strings.ToLower(c.event.Text), phrase)
		if literal {
			score[i].Score = 2*score[i].Score + 1
		}
		if score[i].Score == 0 {
			continue
		}
		if len(q) > 0 && learn.Rank(q, [][]string{learn.Terms(c.title)})[0].Words > 0 {
			score[i].Score *= 1.2
		}
		days := max(0, now.Sub(c.event.Time).Hours()/24)
		score[i].Score *= 1 + 0.5*30/(30+days)
		order = append(order, i)
	}
	slices.SortStableFunc(order, func(x, y int) int {
		return cmp.Or(-cmp.Compare(score[x].Score, score[y].Score), found[y].event.Time.Compare(found[x].event.Time))
	})
	take := func(perChat int) {
		used := map[string]int{}
		for _, h := range hits {
			used[h.Session]++
		}
		for n, i := range order {
			if i < 0 || len(hits) == recallHits || used[found[i].chat] >= perChat {
				continue
			}
			c := found[i]
			order[n] = -1
			if learn.Sensitive(c.event.Text) || a.red.String(c.event.Text) != c.event.Text {
				continue
			}
			used[c.chat]++
			role := "owner"
			if c.event.Type == EvDone {
				role = "assistant"
			}
			hits = append(hits, tools.ChatMatch{Session: c.chat, Title: a.red.String(c.title), Date: c.event.Time.UTC().Format(time.RFC3339), Role: role, Excerpt: excerptFor(c.event.Text, q, phrase)})
		}
	}
	take(recallPerChat)
	take(recallHits)
	return hits
}

// excerptFor cuts the part of text that holds the most of the query's words.
func excerptFor(text string, q []string, phrase string) string {
	if len(text) <= excerptBytes {
		return text
	}
	at := strings.Index(strings.ToLower(text), phrase)
	if at < 0 || at >= len(text) {
		type word struct{ at, term int }
		var words []word
		pos := 0
		for _, w := range strings.Fields(text) {
			i := strings.Index(text[pos:], w) + pos
			pos = i + len(w)
			for _, t := range learn.Terms(w) {
				if n := slices.IndexFunc(q, func(x string) bool { return x == t || len(x) >= 4 && strings.HasPrefix(t, x) }); n >= 0 {
					words = append(words, word{i, n})
				}
			}
		}
		best := 0
		at = 0
		for i, w := range words {
			seen := map[int]bool{}
			for _, x := range words[i:] {
				if x.at-w.at > excerptBytes-80 {
					break
				}
				seen[x.term] = true
			}
			if len(seen) > best {
				best, at = len(seen), w.at
			}
		}
	}
	start := max(0, at-60)
	if start > 0 {
		// Begin at a word, not in the middle of one.
		if sp := strings.IndexAny(text[start:min(start+30, len(text))], " \n"); sp >= 0 && start+sp+1 <= at {
			start += sp + 1
		}
	}
	end := min(len(text), start+excerptBytes)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	return strings.ToValidUTF8(text[start:end], "")
}
