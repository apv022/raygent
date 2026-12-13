// Package workspace reads a Coder session's working folder: which repository and branch it is,
// which files differ from the last commit, and the diff of one of them. Everything here only
// reads: git runs with optional locks off, no fsmonitor, no external diff or textconv, so
// looking never changes the repository or runs a command the repository configured.
//
// A Baseline is the folder as a Coder task found it. Comparing the folder now with it tells
// the owner which changes the task made and which were already there, without storing file
// contents: only a hash per changed file.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits on what is read and returned.
const (
	MaxFiles     = 500       // changed files listed
	MaxDiffBytes = 256 << 10 // diff text returned for one file
	maxHashBytes = 64 << 20  // larger files are compared by size and time instead of content
	gitTimeout   = 15 * time.Second
)

// Where a change came from, compared with a Baseline.
const (
	OriginTask   = "task"   // the file was unchanged when the task started
	OriginBefore = "before" // already changed when the task started, and the task left it as it was
	OriginBoth   = "both"   // already changed when the task started, and changed again since
)

// File is one changed path.
type File struct {
	Path string `json:"path"` // relative to the repository root, slash-separated
	// Status is modified, added, deleted, renamed, copied, typechange, untracked or conflict.
	Status string `json:"status"`
	Staged bool   `json:"staged,omitempty"`
	From   string `json:"from,omitempty"`   // the old path of a rename or copy
	Origin string `json:"origin,omitempty"` // task, before or both; empty without a baseline
}

// Status is the working folder now.
type Status struct {
	Dir    string `json:"dir"`              // the working folder
	Repo   string `json:"repo,omitempty"`   // the repository root; empty when not in one
	Branch string `json:"branch,omitempty"` // empty when HEAD is detached
	Head   string `json:"head,omitempty"`   // short commit id; empty before the first commit
	Files  []File `json:"files"`
	// More is true when there were more than MaxFiles changes.
	More bool `json:"more,omitempty"`
	// Note says why there is no repository information, in words for the owner.
	Note string `json:"note,omitempty"`
	// Since is set when the status is compared with a baseline.
	Since *Since `json:"since,omitempty"`
}

// Since is how the folder compares with the start of a task.
type Since struct {
	Time       time.Time `json:"time"`
	Head       string    `json:"head,omitempty"`       // HEAD when the task started
	Branch     string    `json:"branch,omitempty"`     // branch when the task started
	HeadMoved  bool      `json:"head_moved,omitempty"` // a commit, checkout or reset happened since
	Cleaned    []string  `json:"cleaned,omitempty"`    // changed at the start, unchanged now
	Unreadable bool      `json:"unreadable,omitempty"` // the baseline was missing or damaged
}

// Baseline is the folder when a task started.
type Baseline struct {
	Time   time.Time `json:"time"`
	Dir    string    `json:"dir"`
	Repo   string    `json:"repo,omitempty"`
	Branch string    `json:"branch,omitempty"`
	Head   string    `json:"head,omitempty"`
	// Changed maps each path that differed from the last commit to a fingerprint of its
	// content then ("deleted" for a missing file).
	Changed map[string]string `json:"changed,omitempty"`
}

// FileDiff is the change of one file against the last commit.
type FileDiff struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Origin    string `json:"origin,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Text      string `json:"text,omitempty"` // unified diff
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ErrNotChanged is returned for a diff of a path that has no change.
var ErrNotChanged = errors.New("that file has no changes")

// git runs a read-only git command in dir.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{
		"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotepath=off",
		"-c", "color.ui=false", "-C", dir,
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat",
		"LC_ALL=C")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.Bytes(), errors.New(msg)
	}
	return out.Bytes(), nil
}

// Read returns the status of the working folder dir.
func Read(ctx context.Context, dir string) (Status, error) {
	st := Status{Dir: dir, Files: []File{}}
	if dir == "" {
		st.Note = "No working folder is set."
		return st, nil
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		st.Note = "The working folder doesn't exist."
		return st, nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		st.Note = "git isn't installed on this device, so changes can't be shown."
		return st, nil
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		st.Note = "The working folder isn't a git repository."
		return st, nil
	}
	st.Repo = strings.TrimSpace(string(top))
	out, err := git(ctx, st.Repo, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return st, fmt.Errorf("git status: %w", err)
	}
	parseStatus(out, &st)
	return st, nil
}

func parseStatus(out []byte, st *Status) {
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if r == "" {
			continue
		}
		switch r[0] {
		case '#':
			if v, ok := strings.CutPrefix(r, "# branch.oid "); ok && v != "(initial)" {
				st.Head = v[:min(len(v), 12)]
			} else if v, ok := strings.CutPrefix(r, "# branch.head "); ok && v != "(detached)" {
				st.Branch = v
			}
			continue
		case '?':
			add(st, File{Path: r[2:], Status: "untracked"})
		case '1':
			f := strings.SplitN(r, " ", 9)
			if len(f) == 9 {
				add(st, File{Path: f[8], Status: status(f[1]), Staged: f[1][0] != '.'})
			}
		case '2':
			f := strings.SplitN(r, " ", 10)
			if len(f) == 10 {
				from := ""
				if i+1 < len(recs) {
					i++
					from = recs[i]
				}
				s := "renamed"
				if f[8] != "" && f[8][0] == 'C' {
					s = "copied"
				}
				add(st, File{Path: f[9], Status: s, Staged: f[1][0] != '.', From: from})
			}
		case 'u':
			f := strings.SplitN(r, " ", 11)
			if len(f) == 11 {
				add(st, File{Path: f[10], Status: "conflict"})
			}
		}
	}
	sort.Slice(st.Files, func(i, j int) bool { return st.Files[i].Path < st.Files[j].Path })
}

func add(st *Status, f File) {
	if len(st.Files) >= MaxFiles {
		st.More = true
		return
	}
	st.Files = append(st.Files, f)
}

// status names an XY code of porcelain v2: the work tree's change wins over the index's.
func status(xy string) string {
	c := xy[1]
	if c == '.' {
		c = xy[0]
	}
	switch c {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'T':
		return "typechange"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	}
	return "modified"
}

// Snapshot records dir as a task finds it. A folder outside a repository has a baseline with
// no Repo, so later reads still say so.
func Snapshot(ctx context.Context, dir string) (Baseline, error) {
	st, err := Read(ctx, dir)
	b := Baseline{Time: time.Now().UTC(), Dir: dir, Repo: st.Repo, Branch: st.Branch, Head: st.Head}
	if err != nil {
		return b, err
	}
	if len(st.Files) > 0 {
		b.Changed = make(map[string]string, len(st.Files))
		for _, f := range st.Files {
			b.Changed[f.Path] = fingerprint(st.Repo, f.Path)
		}
	}
	return b, nil
}

// fingerprint identifies a file's content without keeping it.
func fingerprint(repo, rel string) string {
	p := filepath.Join(repo, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err != nil {
		return "deleted"
	}
	h := sha256.New()
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		t, _ := os.Readlink(p)
		io.WriteString(h, "link:"+t)
	case !fi.Mode().IsRegular():
		return fmt.Sprintf("other:%v", fi.Mode().Type())
	case fi.Size() > maxHashBytes:
		return fmt.Sprintf("size:%d:%d", fi.Size(), fi.ModTime().UnixNano())
	default:
		f, err := os.Open(p)
		if err != nil {
			return "unreadable"
		}
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "unreadable"
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Compare marks each file of st with where its change came from and fills st.Since.
func (b Baseline) Compare(st *Status) {
	st.Since = &Since{Time: b.Time, Head: b.Head, Branch: b.Branch,
		HeadMoved: b.Repo != "" && st.Repo != "" && b.Head != st.Head}
	now := make(map[string]bool, len(st.Files))
	for i := range st.Files {
		f := &st.Files[i]
		now[f.Path] = true
		was, ok := b.Changed[f.Path]
		switch {
		case !ok:
			f.Origin = OriginTask
		case fingerprint(st.Repo, f.Path) == was:
			f.Origin = OriginBefore
		default:
			f.Origin = OriginBoth
		}
	}
	for p := range b.Changed {
		if !now[p] && !st.More {
			st.Since.Cleaned = append(st.Since.Cleaned, p)
		}
	}
	sort.Strings(st.Since.Cleaned)
}

// Diff returns the change of path in st's repository against the last commit. Only a path that
// st lists as changed can be read, so this never shows an arbitrary file.
func Diff(ctx context.Context, st Status, path string) (FileDiff, error) {
	var f *File
	for i := range st.Files {
		if st.Files[i].Path == path {
			f = &st.Files[i]
			break
		}
	}
	if f == nil || st.Repo == "" {
		return FileDiff{}, ErrNotChanged
	}
	d := FileDiff{Path: f.Path, Status: f.Status, Origin: f.Origin}
	if f.Status == "untracked" || st.Head == "" {
		return wholeFile(st.Repo, f.Path, d)
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "-M", "HEAD", "--"}
	if f.From != "" {
		args = append(args, f.From)
	}
	out, err := git(ctx, st.Repo, append(args, f.Path)...)
	if err != nil {
		return d, fmt.Errorf("git diff: %w", err)
	}
	text := string(out)
	if strings.Contains(text, "\nBinary files ") || strings.HasPrefix(text, "Binary files ") ||
		strings.Contains(text, "\nGIT binary patch") {
		d.Binary = true
		return d, nil
	}
	d.Text, d.Truncated = cut(text)
	d.Added, d.Removed = count(d.Text)
	return d, nil
}

// wholeFile shows a file git doesn't track yet as all added lines.
func wholeFile(repo, rel string, d FileDiff) (FileDiff, error) {
	p := filepath.Join(repo, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err != nil {
		if d.Status == "deleted" {
			return d, nil
		}
		return d, err
	}
	if !fi.Mode().IsRegular() {
		d.Binary = true
		return d, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return d, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxDiffBytes+1))
	if err != nil {
		return d, err
	}
	if looksBinary(b) {
		d.Binary = true
		return d, nil
	}
	if len(b) > MaxDiffBytes {
		b, d.Truncated = b[:MaxDiffBytes], true
	}
	body := strings.TrimSuffix(string(b), "\n")
	lines := strings.Split(body, "\n")
	if body == "" {
		lines = nil
	}
	var w strings.Builder
	// A git-style header, so the diffs of a whole change set join into one patch git apply takes.
	mode := "100644"
	if fi.Mode()&0o111 != 0 {
		mode = "100755"
	}
	fmt.Fprintf(&w, "diff --git a/%s b/%s\nnew file mode %s\n--- /dev/null\n+++ b/%s\n", rel, rel, mode, rel)
	if len(lines) > 0 {
		fmt.Fprintf(&w, "@@ -0,0 +1,%d @@\n", len(lines))
	}
	for _, l := range lines {
		w.WriteString("+" + l + "\n")
	}
	text, cutAgain := cut(w.String())
	d.Text, d.Truncated = text, d.Truncated || cutAgain
	d.Added, _ = count(d.Text)
	return d, nil
}

func looksBinary(b []byte) bool {
	head := b[:min(len(b), 8000)]
	if bytes.IndexByte(head, 0) >= 0 {
		return true
	}
	// A cut can split a character at the end; only the part before the last few bytes counts.
	if len(head) > 4 {
		head = head[:len(head)-4]
	}
	return !utf8.Valid(head)
}

func cut(s string) (string, bool) {
	if len(s) <= MaxDiffBytes {
		return s, false
	}
	s = s[:MaxDiffBytes]
	if i := strings.LastIndexByte(s, '\n'); i > 0 {
		s = s[:i+1]
	}
	return s, true
}

func count(diff string) (added, removed int) {
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		case strings.HasPrefix(l, "+"):
			added++
		case strings.HasPrefix(l, "-"):
			removed++
		}
	}
	return
}

// Save writes b to path atomically.
func (b Baseline) Save(path string) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".workspace-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Load reads a baseline written by Save.
func Load(path string) (Baseline, error) {
	var b Baseline
	data, err := os.ReadFile(path)
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal(data, &b)
}
