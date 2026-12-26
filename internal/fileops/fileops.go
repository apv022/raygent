// Package fileops reads, searches and changes files for the model. The same code runs in
// Raygent for the host's files and inside a container box (through internal/proc) for its files,
// so there the paths, links and permissions are exactly what the shell sees.
//
// It checks no rules: callers decide first. Changes are verified whole before anything is
// written, land by rename, and are undone when a later file of the same change fails.
package fileops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
)

// What one result shows at most. It stays under the core's own cap, so nothing is cut twice.
const (
	MaxLines = 1900
	MaxBytes = 46 << 10
	maxLine  = 2000
	// maxFile bounds what is loaded to edit, and what an image or PDF may be.
	maxFile = 32 << 20
)

// Edit replaces Old by New, once or (All) everywhere.
type Edit struct {
	Old string `json:"old"`
	New string `json:"new"`
	All bool   `json:"all,omitempty"`
}

// Request is one operation: read, list, write, edit, patch or search, or raw for the engine.
type Request struct {
	Op   string `json:"op"`
	Dir  string `json:"dir"` // relative paths start here
	Path string `json:"path,omitempty"`

	Offset int    `json:"offset,omitempty"` // first line from 1, negative counts from the end; a PDF's page
	Limit  int    `json:"limit,omitempty"`
	Region [4]int `json:"region,omitzero"` // image: x, y, width, height

	Content string `json:"content,omitempty"`
	Data    []byte `json:"data,omitempty"` // write: instead of Content, byte for byte
	Edits   []Edit `json:"edits,omitempty"`
	Patch   string `json:"patch,omitempty"`

	Pattern    string `json:"pattern,omitempty"`
	Glob       string `json:"glob,omitempty"`
	Files      bool   `json:"files,omitempty"` // match file names, not contents
	Context    int    `json:"context,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
	Literal    bool   `json:"literal,omitempty"`
	All        bool   `json:"all,omitempty"` // search ignored files too

	// NoFollow refuses a link as the file to change: the host's caller resolved the path already.
	NoFollow bool `json:"no_follow,omitempty"`
	// Check, on the host, is asked about every path a patch names, resolved. It returns the path to use.
	Check func(path string) (string, error) `json:"-"`
	// Allow, on the host, says whether a search may show a file it finds.
	Allow func(path string) bool `json:"-"`
}

// Change is one file changed.
type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // added, updated, deleted, moved
	To   string `json:"to,omitempty"`
}

// Result is what the model reads, and what changed.
type Result struct {
	Text    string   `json:"text"`
	Error   bool     `json:"error,omitempty"`
	Changes []Change `json:"changes,omitempty"`
	Data    []byte   `json:"data,omitempty"` // raw: the whole file
	Missing bool     `json:"missing,omitempty"`
}

func failf(format string, a ...any) Result {
	return Result{Text: fmt.Sprintf(format, a...), Error: true}
}

// Serve runs a JSON request and returns a JSON result.
func Serve(ctx context.Context, b []byte) []byte {
	var q Request
	r := Result{}
	if err := json.Unmarshal(b, &q); err != nil {
		r = failf("bad file request: %v", err)
	} else {
		r = Do(ctx, q)
	}
	out, _ := json.Marshal(r)
	return out
}

// Do runs one operation.
func Do(ctx context.Context, q Request) Result {
	if q.Op != "patch" && q.Op != "search" || q.Path != "" {
		if strings.ContainsRune(q.Path, 0) {
			return failf("path contains a NUL byte")
		}
		q.Path = q.abs(q.Path)
	}
	switch q.Op {
	case "read":
		return read(ctx, q)
	case "list":
		return list(q)
	case "write":
		return write(q)
	case "edit":
		return edit(q)
	case "raw":
		return raw(q)
	case "patch":
		return patch(q)
	case "search":
		return search(ctx, q)
	}
	return failf("unknown file operation %q", q.Op)
}

// raw returns a whole file as it is, up to Limit bytes.
func raw(q Request) Result {
	st, err := os.Stat(q.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{Text: q.show(q.Path) + " does not exist", Error: true, Missing: true}
	}
	if err != nil {
		return q.why(q.Path, err)
	}
	if !st.Mode().IsRegular() {
		return failf("%s is not an ordinary file", q.show(q.Path))
	}
	if q.Limit > 0 && st.Size() > int64(q.Limit) {
		return failf("%s has %d bytes; at most %d. Split it, or keep only the fields that matter", q.show(q.Path), st.Size(), q.Limit)
	}
	b, err := os.ReadFile(q.Path)
	if err != nil {
		return q.why(q.Path, err)
	}
	return Result{Data: b}
}

func (q Request) abs(p string) string {
	if p == "" || p == "." {
		return filepath.Clean(q.Dir)
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(q.Dir, p)
}

// show is a path as the model would write it: relative when it is below the working directory.
func (q Request) show(p string) string {
	if rel, err := filepath.Rel(q.Dir, p); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return p
}

// why makes an error from the system short and names the path once.
func (q Request) why(p string, err error) Result {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	if errors.Is(err, fs.ErrNotExist) {
		return failf("%s does not exist.%s", q.show(p), q.similar(p))
	}
	return failf("%s: %v", q.show(p), err)
}

// similar suggests names close to a missing one.
func (q Request) similar(p string) string {
	dir := filepath.Dir(p)
	ents, err := os.ReadDir(dir)
	if err != nil {
		for dir != "/" && dir != "." {
			dir = filepath.Dir(dir)
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return " The nearest folder that exists is " + q.show(dir) + "."
			}
		}
		return ""
	}
	want := strings.ToLower(filepath.Base(p))
	type cand struct {
		name string
		d    int
	}
	var cs []cand
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		d := distance(want, n)
		if strings.Contains(n, want) || strings.Contains(want, n) && len(n) > 2 {
			d = min(d, 2)
		}
		if d <= max(2, len(want)/4) {
			cs = append(cs, cand{e.Name(), d})
		}
	}
	if len(cs) == 0 {
		return ""
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].d < cs[j].d })
	var names []string
	for _, c := range cs[:min(3, len(cs))] {
		names = append(names, q.show(filepath.Join(dir, c.name)))
	}
	return " Did you mean " + strings.Join(names, " or ") + "?"
}

func distance(a, b string) int {
	if len(a) > 200 || len(b) > 200 {
		return 1 << 20
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(b)]
}

func read(ctx context.Context, q Request) Result {
	f, err := openRead(q.Path)
	if err != nil {
		return q.why(q.Path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return q.why(q.Path, err)
	}
	if st.IsDir() {
		return list(q)
	}
	if !st.Mode().IsRegular() {
		return failf("%s is not an ordinary file", q.show(q.Path))
	}
	br := bufio.NewReaderSize(f, 64<<10)
	head, _ := br.Peek(8000)
	if kind := mediaKind(head); kind != "" {
		return readMedia(ctx, q, kind, br, st.Size())
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return failf("%s is a binary file of %d bytes, not shown. Use the shell (file, xxd, strings) to look into it", q.show(q.Path), st.Size())
	}
	limit := q.Limit
	if limit <= 0 || limit > MaxLines {
		limit = MaxLines
	}
	if q.Offset < 0 {
		return tail(q, br, -q.Offset, limit)
	}
	start := max(q.Offset, 1)
	var b strings.Builder
	n, shown, total := 0, 0, 0
	full := false
	for {
		line, ok, err := readLine(br)
		if err != nil {
			return q.why(q.Path, err)
		}
		if !ok {
			break
		}
		total++
		if n++; n < start || full {
			continue
		}
		if shown == limit || b.Len()+len(line)+12 > MaxBytes && shown > 0 {
			full = true
			continue
		}
		fmt.Fprintf(&b, "%d: %s\n", n, line)
		shown++
	}
	switch {
	case total == 0:
		return Result{Text: "(empty file)"}
	case shown == 0:
		return failf("%s has %d lines; line %d is past the end", q.show(q.Path), total, start)
	case full:
		fmt.Fprintf(&b, "[lines %d to %d of %d. Continue with offset %d]", start, start+shown-1, total, start+shown)
	case start > 1:
		fmt.Fprintf(&b, "[lines %d to %d of %d, the end]", start, start+shown-1, total)
	}
	return Result{Text: b.String()}
}

// tail shows the last want lines.
func tail(q Request, br *bufio.Reader, want, limit int) Result {
	want = min(want, limit)
	var keep []string
	total := 0
	for {
		line, ok, err := readLine(br)
		if err != nil {
			return q.why(q.Path, err)
		}
		if !ok {
			break
		}
		total++
		if keep = append(keep, line); len(keep) > want {
			keep = keep[1:]
		}
	}
	size := 0
	for i := len(keep) - 1; i >= 0; i-- {
		if size += len(keep[i]) + 12; size > MaxBytes {
			keep = keep[i+1:]
			break
		}
	}
	var b strings.Builder
	first := total - len(keep) + 1
	for i, l := range keep {
		fmt.Fprintf(&b, "%d: %s\n", first+i, l)
	}
	fmt.Fprintf(&b, "[lines %d to %d of %d, the end]", first, total, total)
	return Result{Text: b.String()}
}

// readLine returns one line without its ending, cut when it is very long.
func readLine(br *bufio.Reader) (string, bool, error) {
	var out []byte
	got, long := false, 0
	for {
		part, err := br.ReadSlice('\n')
		got = got || len(part) > 0
		if len(out) < maxLine*4 {
			out = append(out, part...)
		} else {
			long += len(part)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return "", false, err
		}
		break
	}
	if !got {
		return "", false, nil
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r")
	return ClipLine(strings.ToValidUTF8(s, "\uFFFD"), long), true, nil
}

// ClipLine cuts a very long line and says how much is missing.
func ClipLine(s string, more int) string {
	if len(s) <= maxLine && more == 0 {
		return s
	}
	cut := min(len(s), maxLine)
	for cut > 0 && cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s [line cut, %d bytes more]", s[:cut], len(s)-cut+more)
}

func openRead(p string) (*os.File, error) {
	// O_NONBLOCK: a pipe with no writer must not hang the call.
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func list(q Request) Result {
	ents, err := os.ReadDir(q.Path)
	if err != nil {
		return q.why(q.Path, err)
	}
	start := max(q.Offset, 1)
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	var b strings.Builder
	for i, e := range ents {
		if i+1 < start {
			continue
		}
		if i+1 >= start+limit {
			fmt.Fprintf(&b, "[%d entries. Continue with offset %d]\n", len(ents), start+limit)
			break
		}
		switch info, err := e.Info(); {
		case e.IsDir():
			b.WriteString(e.Name() + "/\n")
		case e.Type()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(filepath.Join(q.Path, e.Name()))
			b.WriteString(e.Name() + " -> " + to + "\n")
		case err == nil && info.Mode().IsRegular():
			fmt.Fprintf(&b, "%s  %d\n", e.Name(), info.Size())
		default:
			b.WriteString(e.Name() + "\n")
		}
	}
	if b.Len() == 0 {
		return Result{Text: "(empty folder)"}
	}
	return Result{Text: b.String()}
}

// locks serialize changes to the same file, whichever calls they come from.
var locks sync.Map

func lock(paths ...string) func() {
	paths = slices.Compact(slices.Sorted(slices.Values(paths)))
	var held []*sync.Mutex
	for _, p := range paths {
		m, _ := locks.LoadOrStore(p, &sync.Mutex{})
		m.(*sync.Mutex).Lock()
		held = append(held, m.(*sync.Mutex))
	}
	return func() {
		for _, m := range held {
			m.Unlock()
		}
	}
}

// file is one file's state before a change.
type file struct {
	path   string // the real file, links resolved
	data   []byte
	mode   fs.FileMode
	exists bool
	links  uint64
}

// load reads a file about to change. A missing file is not an error.
func load(p string, noFollow bool) (file, error) {
	f := file{path: p, mode: 0o644}
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		if noFollow {
			return f, errors.New("it is a link")
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return f, fmt.Errorf("it is a link to something that does not exist: %w", err)
		}
		f.path = real
		if st, err = os.Stat(real); err != nil {
			return f, err
		}
	}
	if st.IsDir() {
		return f, errors.New("it is a folder")
	}
	if !st.Mode().IsRegular() {
		return f, errors.New("it is not an ordinary file")
	}
	if st.Size() > maxFile {
		return f, fmt.Errorf("it is larger than %d MiB; change it with the shell", maxFile>>20)
	}
	f.exists, f.mode = true, st.Mode().Perm()
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		f.links = uint64(s.Nlink)
	}
	f.data, err = os.ReadFile(f.path)
	return f, err
}

// store writes a file whole. A rename replaces it, so nobody reads half a file; a file with a
// second name, or one that is a mount of its own, is written in place.
func (f file) store(data []byte) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if f.links <= 1 {
		if err := f.replace(dir, data); err == nil {
			return nil
		} else if !f.exists || errors.Is(err, syscall.ENOSPC) {
			return err
		}
	}
	w, err := os.OpenFile(f.path, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	// Written over the old text and cut to length last, so that a full disk leaves room to put the
	// old text back.
	put := func(b []byte) error {
		if _, err := w.WriteAt(b, 0); err != nil {
			return err
		}
		return w.Truncate(int64(len(b)))
	}
	if err = put(data); err != nil {
		if back := put(f.data); back != nil {
			err = fmt.Errorf("%w, and its old text could not be put back: %v", err, back)
		}
	}
	return errors.Join(err, w.Close())
}

func (f file) replace(dir string, data []byte) error {
	t, err := os.CreateTemp(dir, ".raygent-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(data)
	mode := f.mode
	if !f.exists {
		mode = 0o666 &^ umask()
	}
	if err == nil {
		err = t.Chmod(mode)
	}
	if err == nil && f.exists {
		if st, e := os.Stat(f.path); e == nil {
			if s, ok := st.Sys().(*syscall.Stat_t); ok && (int(s.Uid) != os.Geteuid() || int(s.Gid) != os.Getegid()) {
				_ = t.Chown(int(s.Uid), int(s.Gid))
			}
		}
	}
	if err = errors.Join(err, t.Close()); err != nil {
		return err
	}
	return os.Rename(t.Name(), f.path)
}

var umask = sync.OnceValue(func() fs.FileMode {
	m := syscall.Umask(0o022)
	syscall.Umask(m)
	return fs.FileMode(m)
})

func write(q Request) Result {
	if q.Data != nil {
		q.Content = string(q.Data)
	}
	defer lock(q.Path)()
	f, err := load(q.Path, q.NoFollow)
	if err != nil {
		return q.why(q.Path, err)
	}
	if f.exists && string(f.data) == q.Content {
		return Result{Text: q.show(q.Path) + " already has exactly this content"}
	}
	if err := f.store([]byte(q.Content)); err != nil {
		return q.why(q.Path, err)
	}
	lines := strings.Count(q.Content, "\n")
	if q.Content != "" && !strings.HasSuffix(q.Content, "\n") {
		lines++
	}
	if !f.exists {
		return Result{Text: fmt.Sprintf("created %s (%d lines, %d bytes)", q.show(q.Path), lines, len(q.Content)), Changes: []Change{{Path: q.Path, Kind: "added"}}}
	}
	d := Diff(q.show(q.Path), string(f.data), q.Content)
	return Result{Text: fmt.Sprintf("replaced %s (%d lines, %d bytes)\n%s", q.show(q.Path), lines, len(q.Content), clipDiff(d)), Changes: []Change{{Path: q.Path, Kind: "updated"}}}
}

func edit(q Request) Result {
	if len(q.Edits) == 0 {
		return failf("no edits given")
	}
	defer lock(q.Path)()
	f, err := load(q.Path, q.NoFollow)
	if err != nil {
		return q.why(q.Path, err)
	}
	if !f.exists {
		return q.why(q.Path, fs.ErrNotExist)
	}
	if bytes.IndexByte(f.data, 0) >= 0 {
		return failf("%s is a binary file", q.show(q.Path))
	}
	text, count := string(f.data), 0
	var notes []string
	for i, e := range q.Edits {
		out, n, how, err := Replace(text, e.Old, e.New, e.All)
		if err != nil {
			at := ""
			if len(q.Edits) > 1 {
				at = fmt.Sprintf("edit %d of %d: ", i+1, len(q.Edits))
			}
			return failf("%s not changed. %s%v", q.show(q.Path), at, err)
		}
		if how != "" {
			notes = append(notes, how)
		}
		text = out
		count += n
	}
	if text == string(f.data) {
		return failf("%s not changed: the edits leave it as it is", q.show(q.Path))
	}
	if err := f.store([]byte(text)); err != nil {
		return q.why(q.Path, err)
	}
	s := fmt.Sprintf("edited %s (%d replacements)", q.show(q.Path), count)
	if count == 1 {
		s = "edited " + q.show(q.Path)
	}
	if len(notes) > 0 {
		s += ". Matched " + strings.Join(slices.Compact(notes), " and ")
	}
	return Result{Text: s + "\n" + clipDiff(Diff(q.show(q.Path), string(f.data), text)), Changes: []Change{{Path: q.Path, Kind: "updated"}}}
}

func clipDiff(d string) string {
	const lines, size = 160, 12 << 10
	parts := strings.SplitAfter(d, "\n")
	if len(d) <= size && len(parts) <= lines {
		return strings.TrimRight(d, "\n")
	}
	var b strings.Builder
	for i, p := range parts {
		if i == lines || b.Len()+len(p) > size {
			fmt.Fprintf(&b, "[%d more diff lines]", len(parts)-i)
			break
		}
		b.WriteString(p)
	}
	return b.String()
}
