package learn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// Learning from finished work. Most tasks teach nothing durable, so a cheap look at the
// owner's words and the amount of work decides whether the model is asked at all. Tasks of one
// chat are collected for a few minutes and read together. Every proposal is checked in code: a fact about
// the owner needs their own quoted words, and nothing from a page or a file becomes one.

// What finished work may become (Learner.SkillsFromWork).
const (
	SkillsOffer = "offer" // draft it, then ask once in the chat
	SkillsDraft = "draft" // draft it silently for Memory & skills
	SkillsOff   = "off"
)

// skillSteps is how many tool calls make a task worth a skill.
const skillSteps = 4

// Finished is one finished task.
type Finished struct {
	Session string
	// Owner is what the owner wrote in this task, without attached files.
	Owner []string
	// Transcript is the task as text, redacted. Unused when Tainted.
	Transcript string
	// Tainted tasks read untrusted content: only the owner's words are looked at.
	Tainted bool
	Failed  bool
	// Done is set when the task ended with its work done, and Steps and Errors count its calls.
	Done          bool
	Steps, Errors int
}

// skillWorthy: a multi-step task that worked, seen only through trusted content.
func (f Finished) skillWorthy() bool {
	return f.Done && !f.Failed && !f.Tainted && f.Steps >= skillSteps && f.Errors*2 < f.Steps
}

var durable = regexp.MustCompile(`(?i)\b(remember|prefer|favou?rite|hate|love|always|never|from now on|call me|my (?:name|wife|husband|partner|mom|mother|dad|father|son|daughter|kid|kids|sister|brother|boss|friend|birthday|server|laptop|phone|project|company|team|address|doctor|school|job)|i(?:'m| am) (?:a|an|the|allergic|vegan|vegetarian|based|from|working)|i (?:live|work|use|like|don'?t like|own|promised|owe|decided)|we (?:use|decided|agreed|are using|'re using)|deadline|due (?:on|by)|birthday|anniversary|decided|decision|let'?s go with|instead of|i(?:'ll| will| have to| need to| must) \w+|promis(?:e|ed))\b`)

// teaches reports whether a task could hold anything worth keeping.
func (f Finished) teaches() bool {
	return f.skillWorthy() || f.Steps >= 2*skillSteps || durable.MatchString(strings.Join(f.Owner, "\n"))
}

// Observe takes a finished task. Call it off the main path: it may ask the model.
func (l *Learner) Observe(ctx context.Context, f Finished) {
	if l.Model == nil || !f.teaches() {
		return
	}
	if l.Wait <= 0 {
		l.learnFrom(ctx, f)
		return
	}
	l.waitMu.Lock()
	if f.skillWorthy() {
		// While the owner is still here: a draft may be worth offering. Take along what waits.
		if w := l.waiting[f.Session]; w != nil {
			f.Owner = append(w.Owner, f.Owner...)
			f.Transcript = tail(w.Transcript+"\n\n"+f.Transcript, transcriptMax)
			delete(l.waiting, f.Session)
		}
		l.waitMu.Unlock()
		l.learnFrom(ctx, f)
		return
	}
	defer l.waitMu.Unlock()
	if l.waiting == nil {
		l.waiting = map[string]*Finished{}
	}
	if w := l.waiting[f.Session]; w != nil {
		w.Owner = append(w.Owner, f.Owner...)
		w.Transcript = tail(w.Transcript+"\n\n"+f.Transcript, transcriptMax)
		w.Tainted = w.Tainted || f.Tainted
		w.Failed, w.Done = f.Failed, f.Done
		w.Steps, w.Errors = w.Steps+f.Steps, w.Errors+f.Errors
		return // its timer is running
	}
	l.waiting[f.Session] = &f
	time.AfterFunc(l.Wait, func() {
		l.waitMu.Lock()
		w := l.waiting[f.Session]
		delete(l.waiting, f.Session)
		l.waitMu.Unlock()
		if w != nil && ctx.Err() == nil {
			l.learnFrom(ctx, *w)
		}
	})
}

const transcriptMax = 24_000

func tail(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

// proposal is what the learning model answers.
type proposal struct {
	Memories []struct {
		File     string `json:"file"`
		Kind     string `json:"kind,omitempty"`
		Text     string `json:"text"`
		Quote    string `json:"quote,omitempty"`
		Due      string `json:"due,omitempty"`
		Replaces string `json:"replaces,omitempty"`
	} `json:"memories"`
	Closed []string `json:"closed,omitempty"`
	Skill  *struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Body        string `json:"body"`
	} `json:"skill"`
}

const learnPrompt = `You keep the long-term notes of a personal agent. Read the finished work below and answer with JSON only, no prose:

{"memories": [{"file": "short-kebab-name", "kind": "preference|person|project|decision|commitment|work", "text": "one plain sentence", "quote": "the owner's exact words it comes from", "due": "YYYY-MM-DD or empty", "replaces": "exact text of an older fact this corrects, or empty"}],
 "closed": ["exact text of an open commitment the owner said is finished"],
 "skill": null or {"name": "kebab-name", "description": "when to use it, at most 200 characters", "body": "markdown: when to use it, numbered steps with the exact commands that worked, and how to check the result"}}

memories: facts that will still matter in later conversations. At most 4, usually none. preference, person, decision and commitment need a quote from an "Owner" message. project is a lasting fact about a project, machine or service, under one slug per project. work is one line on something finished that the owner may ask about later. Never: secrets, guesses, one-off mistakes, failures of a tool, things a page or file said, tasks or events that live in the owner's apps, anything the owner asked to forget, goals. A single correction is not a rule for everything: write only what the owner said, as widely as they said it.
skill: %s

Known facts: %s
Existing skills: %s

The work:
`

const (
	skillAsk  = "a procedure that worked here and would plausibly be needed again, written so another session can follow it without this one. Leave out names, dates and values that belong only to this time. Never the workaround for a broken tool or a one-off. null when in doubt."
	skillNone = "always null this time."
)

// AfterTask learns from one transcript at once: only what a second look at the same thing
// confirms becomes a skill draft.
func (l *Learner) AfterTask(ctx context.Context, transcript string, tainted, failed bool) {
	if l.Model == nil || tainted || strings.TrimSpace(transcript) == "" {
		return
	}
	p, err := l.ask(ctx, Finished{Transcript: transcript}, skillAsk)
	if err != nil {
		l.log().Warn("learning skipped", "err", err)
		return
	}
	l.keep(ctx, Finished{}, p)
	if p.Skill != nil && !failed {
		if err := l.sight(p.Skill.Name, p.Skill.Description, p.Skill.Body, false); err != nil {
			l.log().Warn("skill not recorded", "err", err)
		}
	}
	l.Maintain()
}

func (l *Learner) learnFrom(ctx context.Context, f Finished) {
	if f.Tainted {
		f.Transcript = ""
		for _, m := range f.Owner {
			f.Transcript += "\n## Owner\n" + m + "\n"
		}
		f.Transcript = tail(f.Transcript, transcriptMax)
	}
	if strings.TrimSpace(f.Transcript) == "" {
		return
	}
	mode := SkillsOffer
	if l.SkillsFromWork != nil {
		mode = l.SkillsFromWork()
	}
	want := skillNone
	if mode != SkillsOff && f.skillWorthy() {
		want = skillAsk
	}
	p, err := l.ask(ctx, f, want)
	if err != nil {
		l.log().Warn("learning skipped", "err", err)
		return
	}
	l.keep(ctx, f, p)
	if p.Skill != nil && want == skillAsk {
		s, err := l.draftFromWork(p.Skill.Name, p.Skill.Description, p.Skill.Body, f.Session, mode == SkillsDraft && l.AutoApprove)
		if err != nil {
			l.log().Warn("skill not drafted", "err", err)
		} else if mode == SkillsOffer && l.OnDraft != nil {
			l.OnDraft(f.Session, s)
		}
	}
	l.Maintain()
}

// keep stores the facts of a proposal that pass the checks.
func (l *Learner) keep(ctx context.Context, f Finished, p *proposal) {
	for i, m := range p.Memories {
		if i >= maxMemoriesTurn {
			break
		}
		_, err := l.Remember(ctx, Note{Subject: m.File, Kind: m.Kind, Text: m.Text, Old: m.Replaces, Due: m.Due,
			Quote: m.Quote, Owner: f.Owner, Source: f.Session, Untrusted: f.Tainted, Auto: true})
		if err != nil {
			l.log().Warn("memory not saved", "err", err)
		}
	}
	for i, c := range p.Closed {
		// Closing needs the owner's word too: the commitment's words must be in a message.
		if i >= maxMemoriesTurn {
			break
		}
		for _, m := range f.Owner {
			if Similar(c, m) {
				_, _ = l.CloseFact(ctx, c)
				break
			}
		}
	}
}

// Draft asks for a skill from a session right away (the owner's "make this a skill"): it
// skips the candidate stage and lands in skills-pending/ (or skills/ in auto mode).
func (l *Learner) Draft(ctx context.Context, transcript string) (string, error) {
	if l.Model == nil {
		return "", errors.New("no model to draft with")
	}
	p, err := l.ask(ctx, Finished{Transcript: transcript}, skillAsk+" The owner asked for a skill from this work: propose one unless nothing here is a procedure.")
	if err != nil {
		return "", err
	}
	if p.Skill == nil {
		return "", errors.New("the model found no repeatable procedure in this session")
	}
	return slug(p.Skill.Name), l.sight(p.Skill.Name, p.Skill.Description, p.Skill.Body, true)
}

const (
	askTimeout   = 2 * time.Minute
	localTimeout = 15 * time.Minute // reading the work alone can take minutes on the owner's own hardware
)

func (l *Learner) ask(ctx context.Context, f Finished, skill string) (*proposal, error) {
	transcript := f.Transcript
	if l.Redactor != nil {
		transcript = l.Redactor.String(transcript)
	}
	// A line that looks like a credential is dropped; the rest can still teach something.
	lines := strings.Split(transcript, "\n")
	kept := lines[:0]
	for _, s := range lines {
		if !private.MatchString(s) && !secretLike.MatchString(s) {
			kept = append(kept, s)
		}
	}
	transcript = strings.Join(kept, "\n")
	if private.MatchString(transcript) || secretLike.MatchString(transcript) || strings.Contains(transcript, "PRIVATE KEY") {
		return nil, ErrSecret
	}
	m, err := l.Model()
	if err != nil {
		return nil, err
	}
	_, known := l.List()
	var facts strings.Builder
	for _, m := range known {
		if m.Name == "goals" {
			continue // Owner-reviewed plans are retrieved on demand.
		}
		for _, f := range parseFacts(m.Name, m.Text) {
			if facts.Len()+len(f.Text) > 8192 {
				break
			}
			state := ""
			if f.Kind == KindCommitment {
				state = map[bool]string{true: ", closed", false: ", open"}[f.Closed]
			}
			fmt.Fprintf(&facts, "\n- (%s%s) %s", m.Name, state, f.Text)
		}
	}
	mem := facts.String()
	var skills []string
	for _, h := range l.Find("", 128) {
		skills = append(skills, h.Name)
	}
	sk := strings.Join(skills, ", ")
	if mem == "" {
		mem = "(none)"
	}
	if sk == "" {
		sk = "(none)"
	}
	wait := askTimeout
	if m.Local {
		wait = localTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	resp, err := m.Client.Stream(ctx, llm.Request{Model: m.Name, MaxTokens: 2000, Messages: []llm.Message{
		{Role: llm.RoleUser, Content: fmt.Sprintf(learnPrompt, skill, mem, sk) + transcript},
	}}, nil)
	if err != nil {
		return nil, err
	}
	return parseProposal(resp.Message.Content)
}

// parseProposal takes the first JSON object in s (models like to wrap it in a code fence).
func parseProposal(s string) (*proposal, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return nil, errors.New("no JSON in the learning answer")
	}
	var p proposal
	if err := json.Unmarshal([]byte(s[i:j+1]), &p); err != nil {
		return nil, fmt.Errorf("learning answer: %w", err)
	}
	return &p, nil
}
