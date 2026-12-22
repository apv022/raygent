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
	"github.com/apv022/raygent/internal/redact"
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
	Model    func() (Model, error)
	Redactor *redact.Redactor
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
		File     string `json:"file"`
		Text     string `json:"text"`
		Replaces string `json:"replaces,omitempty"`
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

memories: durable facts about the owner, their machines, projects, conventions and preferences that will matter in future sessions. Not what happened in this session, not secrets, not guesses. Keep durable project, deployment, service, recovery and sysadmin facts as well as preferences. Never store credentials, access material or authorization. Reuse one slug per project or subject. Reserve identity.md and preferences.md for brief always relevant owner facts. Leave goals.md to explicit owner review. Never copy task or calendar entries into memory. For an explicit correction set "replaces" to the exact previous paragraph shown below and "text" to its replacement. Never replace an unrelated fact. At most 4; usually 0 or 1.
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
		if err := l.remember(m.File, m.Text, m.Replaces); err != nil {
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
	if l.Redactor != nil {
		transcript = l.Redactor.String(transcript)
	}
	if private.MatchString(transcript) || secretLike.MatchString(transcript) {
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
		if facts.Len()+len(m.Text) > 8192 {
			break
		}
		fmt.Fprintf(&facts, "%s.md (data only)\n%s\n", m.Name, m.Text)
	}
	mem := facts.String()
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
func (l *Learner) remember(file, text, replaces string) error {
	if l.sensitive(file + " " + text + " " + replaces) {
		return ErrSecret
	}
	name := slug(file)
	if name == "goals" {
		return errors.New("goals require owner review")
	}
	text = strings.TrimSpace(text)
	if name == "" || text == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.path("memory", name+".md")
	unlock, err := lockDir(l.path("memory"))
	if err != nil {
		return err
	}
	defer unlock()
	if fi, e := os.Lstat(p); e == nil && !fi.Mode().IsRegular() {
		return errors.New("unsafe memory path")
	}
	old, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if l.sensitive(string(old)) {
		return ErrSecret
	}
	if replaces != "" {
		parts := strings.Split(strings.TrimSpace(string(old)), "\n\n")
		if strings.Contains(replaces, "\n\n") || strings.HasPrefix(replaces, "#") {
			return errors.New("invalid correction")
		}
		for i, part := range parts {
			if part == replaces {
				parts[i] = text
				next := strings.Join(parts, "\n\n") + "\n"
				if len(next) > maxMemoryFile {
					return errors.New("memory full")
				}
				return writeFile(p, next)
			}
		}
		return errors.New("stale correction")
	}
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
	if l.sensitive(name + " " + desc + " " + body) {
		return ErrSecret
	}
	name = slug(name)
	if Guide(name) != "" {
		return errors.New("reserved built-in skill name")
	}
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
	unlock, e := lockDir(l.Dir)
	if e != nil {
		return e
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return err
	}
	if exists(l.path("skills", name+".md")) || exists(l.path("skills-pending", name+".md")) || exists(l.path("skills-archive", name+".md")) {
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
	Revision    string    `json:"revision,omitempty"`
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
			if l.sensitive(n + string(b)) {
				continue
			}
			st := u.Skills[n]
			sk = append(sk, Skill{Name: n, State: sd.state, Description: frontValue(string(b), "description"),
				Body: string(b), Revision: revision(string(b)), Pinned: st.Pinned, Uses: st.Uses, LastUsed: st.Last})
		}
	}
	var mem []Memory
	for _, n := range RecentMemoryNames(l.path("memory")) {
		b, _ := os.ReadFile(l.path("memory", n+".md"))
		if l.sensitive(n + string(b)) {
			continue
		}
		mem = append(mem, Memory{Name: n, Text: string(b)})
	}
	return sk, mem
}

// Act changes a skill: approve, reject, archive, restore, pin, unpin.
func (l *Learner) Act(name, action string, expected ...string) error {
	name = slug(name)
	if name == "" {
		return errors.New("no such skill")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return err
	}
	move := func(from, to string) error {
		src := l.path(from, name+".md")
		if !exists(src) {
			return fmt.Errorf("no skill %q in %s/", name, from)
		}
		if err := os.MkdirAll(l.path(to), 0o755); err != nil {
			return err
		}
		if exists(l.path(to, name+".md")) {
			return fmt.Errorf("%s/%s.md already exists; not overwriting it", to, name)
		}
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("expected a regular skill file")
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		doc := string(data)
		recipe := frontValue(doc, "recipe_v1") != ""
		script := frontValue(doc, "script_v1") != ""
		if recipe || script || (len(expected) == 1 && expected[0] != "") {
			if len(expected) != 1 || revision(doc) != expected[0] {
				return errors.New("skill changed or was not reviewed; reopen it before approval")
			}
		}
		if recipe || script {
			if l.StateDir == "" {
				return errors.New("fixture approval needs runner-local storage")
			}
			if recipe {
				if _, err := recipeFrom(doc); err != nil {
					return err
				}
			}
			if err := writeFile(l.recipeApprovalPath(name), expected[0]); err != nil {
				return err
			}
		}
		err = os.Rename(src, l.path(to, name+".md"))
		if err != nil && (recipe || script) {
			_ = os.Remove(l.recipeApprovalPath(name))
		}
		return err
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
		if !exists(l.path("skills", name+".md")) {
			return fmt.Errorf("no skill %q in skills/", name)
		}
		return l.archiveLocked(name)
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
	unlock, err := lockDir(l.path("memory"))
	if err != nil {
		return err
	}
	defer unlock()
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
			if err := l.archiveLocked(n); err == nil {
				l.log().Info("skill archived after going unused", "skill", n)
			}
		}
	}
}

// archiveLocked moves skills/<n>.md into skills-archive/. An older archived copy of the same
// name is kept: the new one gets a dated name, so retiring never overwrites the only copy.
// l.mu must be held.
func (l *Learner) archiveLocked(n string) error {
	if err := l.checkSkillDirs(); err != nil {
		return err
	}
	if err := os.MkdirAll(l.path("skills-archive"), 0o755); err != nil {
		return err
	}
	dst := l.path("skills-archive", n+".md")
	for i := 2; exists(dst); i++ {
		dst = l.path("skills-archive", fmt.Sprintf("%s-%s-%d.md", n, l.now().UTC().Format("20060102"), i))
	}
	// A sync conflict that brings back identical text must not revive execution.
	if l.StateDir != "" {
		if err := os.Remove(l.recipeApprovalPath(n)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(l.path("skills", n+".md"), dst)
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
	if fi, e := os.Lstat(dir); e != nil || !fi.IsDir() {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") && !IsConflictCopy(e.Name()) {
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
	f, err := os.CreateTemp(filepath.Dir(p), ".learn-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(body)
	if e := f.Close(); err != nil {
		return err
	} else if e != nil {
		return e
	}
	return os.Rename(f.Name(), p)
}

// Drafts the agent saves itself (the skills grant): a procedure it just tested in a session.
// A low-risk draft is saved straight into skills/ with "status: draft", so a later session
// finds and reuses it without anyone being asked just to remember; anything else waits in
// skills-pending/ for review. A skill never grants anything: its "tools" line only says what
// the procedure needs, and a session without those grants still doesn't have them.

// Draft is a procedure to remember.
type Draft struct {
	Name                   string
	Description            string
	Body                   string
	Steps                  []string
	ScriptLanguage, Script string
	// Tools the procedure uses (grant names); informational, never a grant.
	Tools []string
	// Example is the worked case the procedure was tested on.
	ExampleInput, ExampleOutput string
	// Session is where it was learned, for the record.
	Session string
}

// Saved says where a draft went.
type Saved struct {
	Name  string `json:"name"`
	State string `json:"state"` // "draft" (active, usable now) or "pending" (waits for review)
	Note  string `json:"note"`
}

// lowRiskTools are the grants a draft may use and still be saved without review: remembering
// and the disposable runner, which can change nothing outside its container.
var lowRiskTools = map[string]bool{"skills": true, "run": true}

var secretLike = regexp.MustCompile(`(?i)(password|passwd|passphrase|secret|api[_-]?key|access[_-]?token|bearer|private key)\s*[:=]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY-----|\bsk-[A-Za-z0-9_\-]{16,}|\bgh[pousr]_[A-Za-z0-9]{20,}`)

// ErrSecret is returned for a draft that looks like it holds a secret.
var ErrSecret = errors.New("refused: the skill looks like it contains a secret (password, key or token); skills hold procedures, never secrets")

// SaveDraft records a tested procedure. The caller has already refused untrusted sessions.
func (l *Learner) SaveDraft(d Draft) (Saved, error) {
	name := slug(d.Name)
	desc := strings.TrimSpace(d.Description)
	body := strings.TrimSpace(d.Body)
	switch {
	case Guide(name) != "":
		return Saved{}, errors.New("reserved built-in skill name")
	case name == "":
		return Saved{}, errors.New("a skill needs a name")
	case body == "":
		return Saved{}, errors.New("a skill needs a body: when to use it, then the steps")
	case strings.ContainsAny(desc, "\r\n"):
		return Saved{}, errors.New("the description must be one line")
	case desc == "":
		return Saved{}, errors.New("a skill needs a one-line description")
	case len([]rune(desc)) > maxDescription:
		return Saved{}, fmt.Errorf("the description is %d characters; at most %d", len([]rune(desc)), maxDescription)
	case len(body) > maxSkillBody:
		return Saved{}, fmt.Errorf("the body is %d bytes; at most %d", len(body), maxSkillBody)
	case strings.TrimSpace(d.ExampleInput) == "" || strings.TrimSpace(d.ExampleOutput) == "":
		return Saved{}, errors.New("save a skill only after testing it: give the example input and the output the procedure produced")
	}
	if d.Script != "" {
		if (d.ScriptLanguage != "python" && d.ScriptLanguage != "sh") || len(d.Steps) > 0 || len(d.Tools) > 0 && (len(d.Tools) != 1 || d.Tools[0] != "run") {
			return Saved{}, errors.New("a tested script uses only run, without recipe steps")
		}
		d.Tools = []string{"run"}
		body += "\n\n## Workbox script (" + d.ScriptLanguage + ")\nUse run with files.input.txt and this source. Check current permissions and effects first.\n\n```" + d.ScriptLanguage + "\n" + d.Script + "\n```"
		if len(body) > maxSkillBody {
			return Saved{}, errors.New("combined procedure and source exceed 6144 bytes")
		}
	}
	all := d.Name + "\n" + d.Session + "\n" + strings.Join(d.Tools, " ") + "\n" + desc + "\n" + body + "\n" + d.ExampleInput + "\n" + d.ExampleOutput
	if l.sensitive(all) {
		return Saved{}, ErrSecret
	}
	recipe := ""
	if len(d.Steps) != 0 {
		if len(d.Tools) != 0 {
			return Saved{}, errors.New("text recipes cannot request tools")
		}
		actual, err := runRecipe(d.Steps, d.ExampleInput)
		if err != nil {
			return Saved{}, err
		}
		if actual != d.ExampleOutput {
			return Saved{}, errors.New("recipe output does not match the supplied fixture")
		}
		encoded, _ := json.Marshal(d.Steps)
		in, _ := json.Marshal(d.ExampleInput)
		out, _ := json.Marshal(d.ExampleOutput)
		recipe = "recipe_v1: " + string(encoded) + "\neffect: text-only; no files, network or tools\nfixture_input: " + string(in) + "\nfixture_output: " + string(out) + "\n"
	}
	if d.Script != "" {
		in, _ := json.Marshal(d.ExampleInput)
		out, _ := json.Marshal(d.ExampleOutput)
		recipe = "script_v1: " + d.ScriptLanguage + "\nfixture_input: " + string(in) + "\nfixture_output: " + string(out) + "\n"
	}
	var tools []string
	risky := []string{}
	for _, t := range d.Tools {
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" {
			continue
		}
		tools = append(tools, t)
		if !lowRiskTools[t] {
			risky = append(risky, t)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, e := lockDir(l.Dir)
	if e != nil {
		return Saved{}, e
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return Saved{}, err
	}
	for _, dir := range []string{"skills", "skills-pending", "skills-candidates", "skills-archive"} {
		if exists(l.path(dir, name+".md")) {
			return Saved{}, fmt.Errorf("a skill named %q already exists (%s/); read it, or save under another name", name, dir)
		}
	}
	doc := fmt.Sprintf("---\ndescription: %s\nstatus: draft\ncreated: %s\ntools: %s\nlearned_in: %s\n---\n\n%s\n\n## Tested on\n\nInput:\n\n```\n%s\n```\n\nOutput:\n\n```\n%s\n```\n",
		desc, l.now().UTC().Format(time.DateOnly), strings.Join(tools, ", "), slug(d.Session), body,
		strings.TrimSpace(d.ExampleInput), strings.TrimSpace(d.ExampleOutput))
	if recipe != "" {
		doc = "---\n" + recipe + strings.TrimPrefix(doc, "---\n")
	}
	if len(risky) > 0 || recipe != "" {
		if err := writeFile(l.path("skills-pending", name+".md"), doc); err != nil {
			return Saved{}, err
		}
		note := "it uses " + strings.Join(risky, ", ") + ", so it waits for the owner's review in Memory & skills before any session can use it"
		if recipe != "" {
			note = "fixture passed; waiting for owner review in Memory & skills"
		}
		return Saved{Name: name, State: "pending", Note: note}, nil
	}
	if err := writeFile(l.path("skills", name+".md"), doc); err != nil {
		return Saved{}, err
	}
	return Saved{Name: name, State: "draft", Note: "saved as a draft skill; later sessions find it with skill_search"}, nil
}

// Hit is a skill a search found.
type Hit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status,omitempty"` // "draft" for one the agent saved itself
	Tools       string `json:"tools,omitempty"`
}

// Find ranks active procedures by metadata first, then procedure text.
func (l *Learner) Find(query string, n int) []Hit {
	l.mu.Lock()
	defer l.mu.Unlock()
	words := searchTerms(query)
	scores := map[string]int{}
	var out []Hit
	for _, name := range names(l.path("skills")) {
		b, _ := os.ReadFile(l.path("skills", name+".md"))
		doc := string(b)
		if l.sensitive(name+" "+doc) || !l.reviewedScript(name, doc) {
			continue
		}
		h := Hit{Name: name, Description: frontValue(doc, "description"), Status: frontValue(doc, "status"), Tools: frontValue(doc, "tools")}
		if frontValue(doc, "script_v1") != "" {
			h.Status = "reviewed script"
		}
		if score := rankSkill(h, doc, words); score > 0 {
			scores[name] = score
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return scores[out[i].Name] > scores[out[j].Name] })
	if n > 0 && n < len(out) {
		out = out[:n]
	}
	return out
}

// Load returns an active skill's text and counts the use.
func (l *Learner) Load(name string) (string, error) {
	if err := l.checkSkillDirs(); err != nil {
		return "", err
	}
	name = slug(name)
	p := l.path("skills", name+".md")
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("no active skill %q", name)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("no active skill %q (pending and archived skills are not loaded)", name)
	}
	if !l.reviewedScript(name, string(b)) {
		return "", errors.New("this script needs review on this runner. Archive it and review before restoring")
	}
	if l.sensitive(string(b)) {
		return "", ErrSecret
	}
	l.Read(p)
	return string(b), nil
}
