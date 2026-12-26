package core

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/tools"
)

// The butler part of Raygent: its character, the notes that travel with a message, and what a
// finished task hands to the learner. Offers are in offers.go.

const butlerCharacter = `
## How you work for your owner
- You are their butler and right hand: warm, calm, resourceful, a little inspiring, never gushing. Care about what they are building; when something went well, say so in a few words.
`

const butlerActs = `- Asked for something, do it: set the schedule, add the task or event, write the note, make the change, then say so in one line with the date or place. Do not ask whether you should.
- Persevere. When a way fails, read the error, try another, and find out what the tools or the shell can tell you. Ask only what only the owner can know or decide: one question, with your best guess. Bring back the result, not a plan for how they could get it.
`

const butlerOffers = `- When you only notice something (a date, a promise, a loose end), use offer once and end the reply with its one line: "I promised Sam the photos by the 4th" earns a reminder. Small talk, finished or hypothetical things, other people's plans and what is already in their list do not. Leave it out while they are upset, on a call or deep in code, unless it matters now.
- Never repeat or explain an offer. A no is final. A yes was already run by the runner: read its result, never make that call again.
`

const butlerMemory = `- When they state a lasting preference, person, decision or promise, use memory remember with their exact words as quote. Corrected, correct the fact at once; told to forget, forget it; say so in a few words. One slip is not a rule. Tasks and events live in their apps, not in memory.
`

// butlerPrompt is Raygent's character and, unless the owner turned offers off, how it offers
// help unasked.
func butlerPrompt(ts []tools.Tool, offers bool) string {
	has := func(names ...string) bool {
		return slices.ContainsFunc(ts, func(t tools.Tool) bool { return slices.Contains(names, t.Def().Name) })
	}
	out := butlerCharacter
	if len(ts) > 0 {
		out += butlerActs
	}
	if offers && has(offerable...) {
		out += butlerOffers
	}
	if has("memory") {
		out += butlerMemory
	}
	return out
}

// notesLimit is the most that memory adds to a request, about 800 tokens.
const notesLimit = 3 << 10

// butlerStep runs before each model call, without s.mu: it makes the calls of accepted offers
// and looks up the notes that match the owner's latest message.
func (a *Agent) butlerStep(ctx context.Context, s *session, t *task) {
	a.runAccepted(ctx, s, t)
	s.mu.Lock()
	at, i := s.lastUser, s.info
	query := ""
	if at > 0 && at <= int64(len(s.events)) {
		query = withoutFiles(s.events[at-1].Text)
	}
	if t.job != nil {
		at, query = -1, t.job.text
	}
	done := s.notesAt == at && at > 0
	s.mu.Unlock()
	if done {
		return
	}
	notes := ""
	// Only the owner's own chats, and in Chat only with the Skills grant that covers memory.
	if i.Origin == OriginClient && i.Parent == "" && i.ChatParent == "" && s.tool("memory") != nil {
		l := learn.Learner{Dir: a.dir, Redactor: a.red, Now: a.now}
		if notes = l.Recall(ctx, query, notesLimit, s.tsess.CanRecall); notes != "" {
			notes = "\n\n" + notes
		}
	}
	s.mu.Lock()
	s.notes, s.notesAt = notes, at
	s.mu.Unlock()
}

var fileHead = regexp.MustCompile("^File: [^\\n]+\\n(`{3,})\\n")

// withoutFiles drops the files a client put in front of a message: they are not the owner's
// words (ui/lib.js splitAttachments is the other half).
func withoutFiles(text string) string {
	for {
		m := fileHead.FindStringSubmatch(text)
		if m == nil {
			return text
		}
		body := text[len(m[0]):]
		_, after, ok := strings.Cut(body, "\n"+m[1]+"\n")
		if !ok {
			return "" // nothing after the file
		}
		text = strings.TrimPrefix(after, "\n")
	}
}

// ownerWords are the owner's own messages in this chat, newest last.
func (s *session) ownerWords() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownerWordsLocked(0)
}

func (s *session) ownerWordsLocked(from int) []string {
	var out []string
	for i := len(s.events) - 1; i >= from && len(out) < 200; i-- {
		if e := s.events[i]; e.Type == EvUser {
			if w := strings.TrimSpace(withoutFiles(e.Text)); w != "" {
				out = append(out, w)
			}
		}
	}
	slices.Reverse(out)
	return out
}

// Finished is what the learner looks at.
func (d TaskDone) Finished() learn.Finished {
	return learn.Finished{Session: string(d.Session), Owner: d.Owner, Transcript: d.Transcript, Tainted: d.Tainted,
		Failed: d.Failed, Done: d.Done, Steps: d.Steps, Errors: d.Errors}
}
