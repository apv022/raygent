package learn

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// A skill is skills/<name>.md, or a folder skills/<name>/ with SKILL.md and other files
// (scripts, references) that are read only when needed: the format other agents use too.

// Limits of a skill folder.
const (
	maxSkillFiles = 32
	maxSkillFile  = 64 << 10
	maxSkillTotal = 512 << 10
	keepVersions  = 5
)

// skillPath is the skill's text: the flat file, unless only the folder exists.
func (l *Learner) skillPath(dir, name string) string {
	flat := l.path(dir, name+".md")
	folder := l.path(dir, name, "SKILL.md")
	if !exists(flat) && exists(folder) {
		return folder
	}
	return flat
}

// skillNames lists the skills in dir, flat files and folders, sorted.
func skillNames(dir string) []string {
	out := names(dir)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || slug(n) != n || slices.Contains(out, n) {
			continue
		}
		if st, err := os.Lstat(filepath.Join(dir, n, "SKILL.md")); err == nil && st.Mode().IsRegular() {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func (l *Learner) moveSkill(from, to, name, newName string) error {
	src := l.skillPath(from, name)
	if filepath.Base(src) == "SKILL.md" {
		return os.Rename(filepath.Dir(src), l.path(to, newName))
	}
	return os.Rename(src, l.path(to, newName+".md"))
}

func (l *Learner) removeSkill(dir, name string) error {
	src := l.skillPath(dir, name)
	if l.StateDir != "" {
		_ = os.Remove(l.recipeApprovalPath(name))
	}
	if filepath.Base(src) == "SKILL.md" {
		return os.RemoveAll(filepath.Dir(src))
	}
	return os.Remove(src)
}

// findSkill returns the state and text of a skill wherever it is.
func (l *Learner) findSkill(name string) (state, doc string) {
	for _, sd := range stateDirs {
		if b, err := os.ReadFile(l.skillPath(sd.dir, name)); err == nil {
			return sd.state, string(b)
		}
	}
	return "", ""
}

// skillFiles lists a skill folder's other files, as paths inside it.
func (l *Learner) skillFiles(dir, name string) []string {
	src := l.skillPath(dir, name)
	if filepath.Base(src) != "SKILL.md" {
		return nil
	}
	files, err := folderFiles(filepath.Dir(src))
	if err != nil {
		return nil
	}
	var out []string
	for _, f := range files {
		if f != "SKILL.md" {
			out = append(out, f)
		}
	}
	return out
}

// folderFiles lists the regular files under dir. A link or an oversized folder is an error.
func folderFiles(dir string) ([]string, error) {
	var out []string
	total := int64(0)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s is a link or a special file", rel)
		}
		total += st.Size()
		if len(out) == maxSkillFiles || st.Size() > maxSkillFile || total > maxSkillTotal {
			return fmt.Errorf("a skill folder holds at most %d text files, %d KB each, %d KB in all", maxSkillFiles, maxSkillFile>>10, maxSkillTotal>>10)
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out, err
}

// LoadFile returns one extra file of an active skill folder.
func (l *Learner) LoadFile(name, file string) (string, error) {
	name = slug(name)
	if !slices.Contains(l.skillFiles("skills", name), filepath.ToSlash(filepath.Clean(file))) {
		return "", fmt.Errorf("skill %q has no file %q", name, file)
	}
	root, err := os.OpenRoot(l.path("skills", name))
	if err != nil {
		return "", err
	}
	defer root.Close()
	b, err := root.ReadFile(filepath.Clean(file))
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) || l.sensitive(string(b)) {
		return "", errors.New("not a readable text file")
	}
	return string(b), nil
}

// Files lists the extra files of an active skill.
func (l *Learner) Files(name string) []string { return l.skillFiles("skills", slug(name)) }

// SkillEdit is a new text for a skill. Description and Body replace those parts; a complete
// Doc replaces the file. Revision is the version that was read.
type SkillEdit struct {
	Name, Revision, Description, Body, Doc string
}

// EditSkill changes a skill and keeps the older version in skills-archive/history/. A reviewed recipe
// or script loses its approval with its text, as before.
func (l *Learner) EditSkill(ctx context.Context, e SkillEdit) (Skill, error) {
	name := slug(e.Name)
	if name == "" || Guide(name) != "" {
		return Skill{}, errors.New("built-in guides can't be changed; save your own skill under another name")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.Dir)
	if err != nil {
		return Skill{}, err
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return Skill{}, err
	}
	state, old := l.findSkill(name)
	switch {
	case state == "":
		return Skill{}, fmt.Errorf("no skill %q", name)
	case e.Revision != "" && revision(old) != e.Revision:
		return Skill{}, errors.New("the skill changed since you read it; read it again first")
	case e.Doc == "" && e.Body == "" && e.Description == "":
		return Skill{}, errors.New("nothing to change")
	}
	doc := e.Doc
	if doc == "" {
		front, body := splitFront(old)
		if front == "" {
			front = "description: " + name + "\n"
		}
		if e.Description != "" {
			front = setFront(front, "description", e.Description)
		}
		if strings.TrimSpace(e.Body) != "" {
			body = strings.TrimSpace(e.Body)
		}
		front = setFront(front, "updated", l.now().UTC().Format(time.DateOnly))
		doc = "---\n" + front + "---\n\n" + strings.TrimSpace(body) + "\n"
	}
	if err := l.checkSkillDoc(doc); err != nil {
		return Skill{}, err
	}
	if err := ctx.Err(); err != nil {
		return Skill{}, err
	}
	hist := l.path("skills-archive", "history", name)
	if err := writeFile(filepath.Join(hist, l.now().UTC().Format("20060102-150405.000")+".md"), old); err != nil {
		return Skill{}, err
	}
	if vs := names(hist); len(vs) > keepVersions {
		for _, v := range vs[:len(vs)-keepVersions] {
			_ = os.Remove(filepath.Join(hist, v+".md"))
		}
	}
	i := slices.IndexFunc(stateDirs, func(sd struct{ state, dir string }) bool { return sd.state == state })
	if err := writeFile(l.skillPath(stateDirs[i].dir, name), doc); err != nil {
		return Skill{}, err
	}
	return Skill{Name: name, State: state, Description: frontValue(doc, "description"), Body: doc, Revision: revision(doc)}, nil
}

func (l *Learner) checkSkillDoc(doc string) error {
	switch {
	case !utf8.ValidString(doc) || strings.ContainsRune(doc, 0):
		return errors.New("a skill is plain text")
	case len(doc) > maxSkillFile:
		return fmt.Errorf("a skill's text is at most %d KB", maxSkillFile>>10)
	case frontValue(doc, "description") == "":
		return errors.New("a skill needs a description: what it is for and when to use it")
	case l.sensitive(doc):
		return ErrSecret
	}
	return nil
}

func splitFront(doc string) (front, body string) {
	if !strings.HasPrefix(doc, "---\n") {
		return "", doc
	}
	end := strings.Index(doc[4:], "\n---")
	if end < 0 {
		return "", doc
	}
	_, body, _ = strings.Cut(doc[4+end+1:], "\n")
	return doc[4 : 4+end+1], body
}

// setFront sets one key of the front matter to a single line.
func setFront(front, key, value string) string {
	value = strings.Join(strings.Fields(value), " ")
	var out []string
	done, skipping := false, false
	for _, line := range strings.Split(strings.TrimRight(front, "\n"), "\n") {
		if skipping && strings.HasPrefix(line, " ") {
			continue
		}
		skipping = false
		if strings.HasPrefix(line, key+":") {
			out, done, skipping = append(out, key+": "+value), true, true
			continue
		}
		out = append(out, line)
	}
	if !done {
		out = append(out, key+": "+value)
	}
	return strings.Join(out, "\n") + "\n"
}

// Import copies a standard skill (a folder with SKILL.md, or one Markdown file) from the
// owner's drive into skills-pending/. Nothing in it runs, and what it says about allowed tools
// grants nothing. path is absolute or relative to ImportRoot, and must be inside it.
func (l *Learner) Import(ctx context.Context, path string) (Skill, error) {
	if l.ImportRoot == "" {
		return Skill{}, errors.New("skills can be imported only on a device with SolDrive")
	}
	root, err := filepath.EvalSymlinks(l.ImportRoot)
	if err != nil {
		return Skill{}, err
	}
	src := path
	if !filepath.IsAbs(src) {
		src = filepath.Join(root, src)
	} else if rel, err := filepath.Rel(l.ImportRoot, src); err == nil && filepath.IsLocal(rel) {
		src = filepath.Join(root, rel)
	}
	if src, err = filepath.EvalSymlinks(src); err != nil {
		return Skill{}, fmt.Errorf("no such folder: %s", path)
	}
	if rel, err := filepath.Rel(root, src); err != nil || !filepath.IsLocal(rel) || rel == "." {
		return Skill{}, errors.New("choose a skill folder inside SolDrive")
	}
	st, err := os.Lstat(src)
	if err != nil {
		return Skill{}, err
	}
	dir, files := src, []string{}
	if st.Mode().IsRegular() && strings.HasSuffix(src, ".md") {
		dir, files = filepath.Dir(src), []string{filepath.Base(src)}
	} else if st.IsDir() {
		if files, err = folderFiles(src); err != nil {
			return Skill{}, err
		}
	}
	main := "SKILL.md"
	if len(files) == 1 && files[0] != main && !st.IsDir() {
		main = files[0]
	}
	if !slices.Contains(files, main) {
		return Skill{}, errors.New("no SKILL.md in that folder")
	}
	from, err := os.OpenRoot(dir)
	if err != nil {
		return Skill{}, err
	}
	defer from.Close()
	texts := map[string]string{}
	for _, f := range files {
		b, err := from.ReadFile(filepath.FromSlash(f))
		if err != nil {
			return Skill{}, err
		}
		if len(b) > maxSkillFile || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
			return Skill{}, fmt.Errorf("%s is not a small text file", f)
		}
		if l.sensitive(string(b)) {
			return Skill{}, fmt.Errorf("%s: %w", f, ErrSecret)
		}
		texts[f] = strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	doc := texts[main]
	if err := l.checkSkillDoc(doc); err != nil {
		return Skill{}, err
	}
	name := slug(frontValue(doc, "name"))
	if name == "" {
		name = slug(filepath.Base(src))
	}
	if name == "" || Guide(name) != "" {
		return Skill{}, errors.New("that skill name is taken by a built-in guide")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.Dir)
	if err != nil {
		return Skill{}, err
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return Skill{}, err
	}
	if state, _ := l.findSkill(name); state != "" {
		return Skill{}, fmt.Errorf("a skill named %q already exists (%s); rename or remove it first", name, state)
	}
	if err := ctx.Err(); err != nil {
		return Skill{}, err
	}
	for f, text := range texts {
		dst := l.path("skills-pending", name, filepath.FromSlash(f))
		if len(texts) == 1 {
			dst = l.path("skills-pending", name+".md")
		} else if f == main {
			dst = l.path("skills-pending", name, "SKILL.md")
		}
		if err := writeFile(dst, text); err != nil {
			_ = os.RemoveAll(l.path("skills-pending", name))
			return Skill{}, err
		}
	}
	return Skill{Name: name, State: "pending", Description: frontValue(doc, "description"), Body: doc, Revision: revision(doc), Files: l.skillFiles("skills-pending", name)}, nil
}

// draftFromWork stores a procedure a finished task proved, for review or (active) for use.
func (l *Learner) draftFromWork(name, desc, body, session string, active bool) (Skill, error) {
	name, desc, body = slug(name), strings.Join(strings.Fields(desc), " "), strings.TrimSpace(body)
	if name == "" || body == "" || desc == "" || Guide(name) != "" {
		return Skill{}, errors.New("not a usable skill")
	}
	if r := []rune(desc); len(r) > maxDescription {
		desc = string(r[:maxDescription-1]) + "…"
	}
	if len(body) > maxSkillBody {
		return Skill{}, errors.New("the procedure is too long to be a skill")
	}
	if l.sensitive(name + " " + desc + " " + body) {
		return Skill{}, ErrSecret
	}
	if hits := l.Find("", 0); slices.ContainsFunc(hits, func(h Hit) bool { return Similar(h.Name+" "+h.Description, name+" "+desc) }) {
		return Skill{}, errors.New("a skill like it exists already")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.Dir)
	if err != nil {
		return Skill{}, err
	}
	defer unlock()
	if err := l.checkSkillDirs(); err != nil {
		return Skill{}, err
	}
	switch state, _ := l.findSkill(name); state {
	case "":
	case "candidate":
		_ = l.removeSkill("skills-candidates", name)
	default:
		return Skill{}, fmt.Errorf("a skill named %q exists already (%s)", name, state)
	}
	doc := fmt.Sprintf("---\nname: %s\ndescription: %s\nstatus: draft\ncreated: %s\nlearned_in: %s\n---\n\n%s\n", name, desc, l.now().UTC().Format(time.DateOnly), cleanSource(session), body)
	dir, state := "skills-pending", "pending"
	if active {
		dir, state = "skills", "active"
	}
	if err := writeFile(l.path(dir, name+".md"), doc); err != nil {
		return Skill{}, err
	}
	return Skill{Name: name, State: state, Description: desc, Body: doc, Revision: revision(doc), LearnedIn: cleanSource(session)}, nil
}
