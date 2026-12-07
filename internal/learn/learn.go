// Package learn is how Raygent grows memory and skills (spec sections 7 and 8), off the main
// path: after a task ends, a cheap model reads the finished session and proposes
//
//   - memories: durable facts and preferences, one subject per file in memory/;
//   - a skill: a procedure worth repeating. The first sighting is a candidate
//     (skills-candidates/); a second sighting drafts the skill into skills-pending/, where
//     the owner approves it into skills/ (or auto mode does).
//
// Skills shrink as well as grow: reads of skills/<name>.md are counted, and a skill unused
// for StaleAfter is archived (moved to skills-archive/, never deleted) unless pinned.
//
// Nothing is learned from a tainted session: untrusted content must not become memory.
package learn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// Limits on what is learned, so memory and skills stay small enough for every prompt.
const (
	maxMemoryFile   = 4 << 10
	maxSkillBody    = 6 << 10
	maxDescription  = 60
	maxMemoriesTurn = 4
	// StaleAfter is how long an unpinned skill may go unread before it is archived.
	StaleAfter = 30 * 24 * time.Hour
)

// Model is the cheap model the learner calls.
type Model struct {
	Client llm.Client
	Name   string
}

// Learner learns from finished tasks in an agent directory.
type Learner struct {
	Dir string // the agent directory (the brain; synced)
	// StateDir holds node-local bookkeeping (skill use counts); empty means Dir.
	StateDir string
	// Model returns the model to learn with (the cheap role); nil disables learning.
	Model func() (Model, error)
	// AutoApprove moves drafted skills straight into skills/.
	AutoApprove bool
	Log         *slog.Logger
	Now         func() time.Time

	mu sync.Mutex // serialises file changes
}

func (l *Learner) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Learner) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (l *Learner) path(parts ...string) string {
	return filepath.Join(append([]string{l.Dir}, parts...)...)
}

// proposal is what the learning model answers.
type proposal struct {
	Memories []struct {
		File string `json:"file"`
		Text string `json:"text"`
	} `json:"memories"`
	Skill *struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Body        string `json:"body"`
	} `json:"skill"`
}

const learnPrompt = `You maintain the long-term memory and skills of a personal agent. Read the finished session below and answer with JSON only, no prose:

{"memories": [{"file": "short-kebab-name.md", "text": "one or two plain sentences"}],
 "skill": null or {"name": "kebab-name", "description": "what it is for, at most 60 characters", "body": "markdown: when to use it, then numbered steps, with the exact commands"}}

memories: durable facts about the owner, their machines, projects, conventions and preferences that will matter in future sessions. Not what happened in this session, not secrets, not guesses. Reuse an existing file name when the subject is the same. At most 4; usually 0 or 1.
skill: only a procedure that worked here and would plausibly be repeated (a build, release, setup or fix routine), written so another session can follow it. One-off events are not skills. Usually null.

Existing memory files: %s
Existing skills: %s

The session:
`

// AfterTask learns from a finished session's transcript. It is safe to call concurrently.
func (l *Learner) AfterTask(ctx context.Context, transcript string, tainted, failed bool) {
	if l.Model == nil || tainted || strings.TrimSpace(transcript) == "" {
		return
	}
	p, err := l.ask(ctx, transcript)
	if err != nil {
		l.log().Warn("learning skipped", "err", err)
		return
	}
	for i, m := range p.Memories {
		if i >= maxMemoriesTurn {
			break
		}
		if err := l.remember(m.File, m.Text); err != nil {
			l.log().Warn("memory not saved", "err", err)
		}
	}
	if p.Skill != nil && !failed {
		if err := l.sight(p.Skill.Name, p.Skill.Description, p.Skill.Body, false); err != nil {
			l.log().Warn("skill not recorded", "err", err)
		}
	}
	l.Maintain()
}

// Draft asks for a skill from a session right away (the owner's "make this a skill"): it
// skips the candidate stage and lands in skills-pending/ (or skills/ in auto mode).
func (l *Learner) Draft(ctx context.Context, transcript string) (string, error) {
	if l.Model == nil {
		return "", errors.New("no model to draft with")
	}
	p, err := l.ask(ctx, transcript+"\n\n(The owner asked for a skill from this session: propose one unless nothing here is a procedure.)")
	if err != nil {
		return "", err
	}
	if p.Skill == nil {
		return "", errors.New("the model found no repeatable procedure in this session")
	}
	return slug(p.Skill.Name), l.sight(p.Skill.Name, p.Skill.Description, p.Skill.Body, true)
}

func (l *Learner) ask(ctx context.Context, transcript string) (*proposal, error) {
	m, err := l.Model()
	if err != nil {
		return nil, err
	}
	mem := strings.Join(names(l.path("memory")), ", ")
	sk := strings.Join(names(l.path("skills")), ", ")
	if mem == "" {
		mem = "(none)"
	}
	if sk == "" {
		sk = "(none)"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := m.Client.Stream(ctx, llm.Request{Model: m.Name, MaxTokens: 2000, Messages: []llm.Message{
		{Role: llm.RoleUser, Content: fmt.Sprintf(learnPrompt, mem, sk) + transcript},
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

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// slug turns a name into a safe file stem: lower-case letters, digits and dashes.
func slug(s string) string {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".md")
	s = strings.Trim(slugRe.ReplaceAllString(s, "-"), "-")
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	return s
}

// remember writes text into memory/<file>, appending to a file on the same subject.
func (l *Learner) remember(file, text string) error {
	name := slug(file)
	text = strings.TrimSpace(text)
	if name == "" || text == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.path("memory", name+".md")
	old, _ := os.ReadFile(p)
	if strings.Contains(string(old), text) {
		return nil
	}
	body := strings.TrimRight(string(old), "\n")
	if body == "" {
		body = "# " + strings.ReplaceAll(name, "-", " ")
	}
	body += "\n\n" + text + "\n"
	if len(body) > maxMemoryFile {
		return fmt.Errorf("memory/%s.md is full (%d bytes); not growing it", name, maxMemoryFile)
	}
	return writeFile(p, body)
}

// sight records a skill seen in a session: a candidate the first time, a draft the second
// (or at once when direct).
func (l *Learner) sight(name, desc, body string, direct bool) error {
	name = slug(name)
	desc = strings.TrimSpace(desc)
	if r := []rune(desc); len(r) > maxDescription {
		desc = string(r[:maxDescription-1]) + "…"
	}
	if name == "" || strings.TrimSpace(body) == "" {
		return nil
	}
	if len(body) > maxSkillBody {
		body = body[:maxSkillBody]
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if exists(l.path("skills", name+".md")) || exists(l.path("skills-pending", name+".md")) {
		return nil
	}
	cand := l.path("skills-candidates", name+".md")
	doc := fmt.Sprintf("---\ndescription: %s\ncreated: %s\n---\n\n%s\n", desc, l.now().UTC().Format(time.DateOnly), strings.TrimSpace(body))
	if !direct && !exists(cand) {
		return writeFile(cand, doc)
	}
	_ = os.Remove(cand)
	if l.AutoApprove {
		return writeFile(l.path("skills", name+".md"), doc)
	}
	return writeFile(l.path("skills-pending", name+".md"), doc)
}

// Skill is a skill as the UI lists it.
type Skill struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	State       string    `json:"state"` // active, pending, candidate, archived
	Pinned      bool      `json:"pinned,omitempty"`
	Uses        int       `json:"uses,omitempty"`
	LastUsed    time.Time `json:"last_used,omitzero"`
	Body        string    `json:"body"`
}

// Memory is a memory file as the UI lists it.
type Memory struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

var stateDirs = []struct{ state, dir string }{
	{"active", "skills"}, {"pending", "skills-pending"}, {"candidate", "skills-candidates"}, {"archived", "skills-archive"},
}

// List returns every skill and memory.
func (l *Learner) List() ([]Skill, []Memory) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage()
	var sk []Skill
	for _, sd := range stateDirs {
		for _, n := range names(l.path(sd.dir)) {
			b, _ := os.ReadFile(l.path(sd.dir, n+".md"))
			st := u.Skills[n]
			sk = append(sk, Skill{Name: n, State: sd.state, Description: frontValue(string(b), "description"),
				Body: string(b), Pinned: st.Pinned, Uses: st.Uses, LastUsed: st.Last})
		}
	}
	var mem []Memory
	for _, n := range names(l.path("memory")) {
		b, _ := os.ReadFile(l.path("memory", n+".md"))
		mem = append(mem, Memory{Name: n, Text: string(b)})
	}
	return sk, mem
}

// Act changes a skill: approve, reject, archive, restore, pin, unpin.
func (l *Learner) Act(name, action string) error {
	name = slug(name)
	if name == "" {
		return errors.New("no such skill")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	move := func(from, to string) error {
		src := l.path(from, name+".md")
		if !exists(src) {
			return fmt.Errorf("no skill %q in %s/", name, from)
		}
		if err := os.MkdirAll(l.path(to), 0o755); err != nil {
			return err
		}
		return os.Rename(src, l.path(to, name+".md"))
	}
	switch action {
	case "approve":
		if exists(l.path("skills-candidates", name+".md")) {
			return move("skills-candidates", "skills")
		}
		return move("skills-pending", "skills")
	case "reject":
		for _, d := range []string{"skills-pending", "skills-candidates"} {
			if p := l.path(d, name+".md"); exists(p) {
				return os.Remove(p)
			}
		}
		return fmt.Errorf("no pending skill %q", name)
	case "archive":
		return move("skills", "skills-archive")
	case "restore":
		u := l.usage()
		st := u.Skills[name]
		st.Last = l.now()
		u.Skills[name] = st
		_ = l.saveUsage(u)
		return move("skills-archive", "skills")
	case "pin", "unpin":
		u := l.usage()
		st := u.Skills[name]
		st.Pinned = action == "pin"
		u.Skills[name] = st
		return l.saveUsage(u)
	}
	return fmt.Errorf("unknown action %q", action)
}

// Forget deletes a memory file.
func (l *Learner) Forget(name string) error {
	name = slug(name)
	l.mu.Lock()
	defer l.mu.Unlock()
	return os.Remove(l.path("memory", name+".md"))
}

// usageFile records skill use; it lives beside the skills, not in them.
type usageFile struct {
	Skills map[string]skillUse `json:"skills"`
}

type skillUse struct {
	Uses   int       `json:"uses"`
	Last   time.Time `json:"last"`
	Pinned bool      `json:"pinned,omitempty"`
}

func (l *Learner) usage() usageFile {
	u := usageFile{Skills: map[string]skillUse{}}
	b, err := os.ReadFile(l.usageFile())
	if err == nil {
		_ = json.Unmarshal(b, &u)
	}
	if u.Skills == nil {
		u.Skills = map[string]skillUse{}
	}
	return u
}

func (l *Learner) saveUsage(u usageFile) error {
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(l.usageFile(), string(b)+"\n")
}

// Read records that the agent read path; reads of skills/<name>.md count as uses.
func (l *Learner) Read(path string) {
	dir := l.path("skills") + string(filepath.Separator)
	if !strings.HasPrefix(path, dir) || !strings.HasSuffix(path, ".md") {
		return
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, dir), ".md")
	if strings.ContainsRune(name, filepath.Separator) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage()
	st := u.Skills[name]
	st.Uses++
	st.Last = l.now()
	u.Skills[name] = st
	_ = l.saveUsage(u)
}

// Maintain archives active skills unread for StaleAfter, unless pinned. A skill never read
// is dated from its file's modification time. No model call.
func (l *Learner) Maintain() {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage()
	for _, n := range names(l.path("skills")) {
		st := u.Skills[n]
		if st.Pinned {
			continue
		}
		last := st.Last
		if last.IsZero() {
			if fi, err := os.Stat(l.path("skills", n+".md")); err == nil {
				last = fi.ModTime()
			}
		}
		if !last.IsZero() && l.now().Sub(last) > StaleAfter {
			_ = os.MkdirAll(l.path("skills-archive"), 0o755)
			if err := os.Rename(l.path("skills", n+".md"), l.path("skills-archive", n+".md")); err == nil {
				l.log().Info("skill archived after going unused", "skill", n)
			}
		}
	}
}

func (l *Learner) usageFile() string {
	d := l.StateDir
	if d == "" {
		d = l.Dir
	}
	return filepath.Join(d, "metrics", "skills.json")
}

// IsConflictCopy reports whether name is a copy SolDrive made when two devices edited the
// same file ("ideas (conflict from laptop 2026-11-19 2103).md"): never a skill or a memory.
func IsConflictCopy(name string) bool { return strings.Contains(name, " (conflict from ") }

// names lists the .md file stems in dir, sorted, without conflict copies.
func names(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && !IsConflictCopy(e.Name()) {
			out = append(out, strings.TrimSuffix(e.Name(), ".md"))
		}
	}
	sort.Strings(out)
	return out
}

func frontValue(doc, key string) string {
	if !strings.HasPrefix(doc, "---\n") {
		return ""
	}
	end := strings.Index(doc[4:], "\n---")
	if end < 0 {
		return ""
	}
	for _, line := range strings.Split(doc[4:4+end], "\n") {
		if v, ok := strings.CutPrefix(line, key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// writeFile writes atomically (temporary file, rename), creating the directory.
func writeFile(p, body string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
