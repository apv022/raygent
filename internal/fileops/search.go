package fileops

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// search finds text in files, or files by name. ripgrep does the work where it is installed;
// otherwise a plain walk does, which leaves out the same files as far as git can tell.
func search(ctx context.Context, q Request) Result {
	if q.Path == "" {
		q.Path = q.abs("")
	}
	ctx, stop := context.WithTimeout(ctx, 60*time.Second)
	defer stop()
	st, err := os.Stat(q.Path)
	if err != nil {
		return q.why(q.Path, err)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	limit = min(limit, MaxLines)
	if q.Files {
		return searchNames(ctx, q, st.IsDir(), limit)
	}
	if q.Pattern == "" {
		return failf("pattern is empty. To list files give files true with a glob such as **/*.go")
	}
	if rg, err := exec.LookPath("rg"); err == nil {
		return searchRg(ctx, q, rg, limit)
	}
	return searchWalk(ctx, q, st.IsDir(), limit)
}

// collector takes result lines until one of the limits.
type collector struct {
	b     strings.Builder
	hits  int
	limit int
	full  bool
}

func (c *collector) add(line string, hit bool) bool {
	if hit && c.hits == c.limit || c.b.Len()+len(line) > MaxBytes {
		c.full = true
		return false
	}
	if hit {
		c.hits++
	}
	c.b.WriteString(line + "\n")
	return true
}

func (c *collector) result(none string, err error) Result {
	if c.hits == 0 && err != nil {
		return failf("%v", err)
	}
	if c.hits == 0 {
		return Result{Text: none}
	}
	s := c.b.String()
	if c.full {
		s += fmt.Sprintf("[stopped after %d matches; there are more. Narrow the pattern, path or glob, or raise limit]", c.hits)
	} else if errors.Is(err, context.DeadlineExceeded) {
		s += "[stopped after 60 seconds; there may be more]"
	}
	return Result{Text: strings.TrimRight(s, "\n")}
}

func searchRg(ctx context.Context, q Request, rg string, limit int) Result {
	args := []string{"--no-config", "--no-heading", "--with-filename", "--line-number", "--color=never", "--null", "--hidden", "--glob=!.git", "--max-columns=400", "--max-columns-preview", "--sort=path"}
	if q.IgnoreCase {
		args = append(args, "-i")
	}
	if q.Literal {
		args = append(args, "-F")
	}
	if q.All {
		args = append(args, "--no-ignore")
	}
	if q.Context > 0 {
		args = append(args, fmt.Sprintf("--context=%d", min(q.Context, 20)))
	}
	if q.Glob != "" {
		args = append(args, "--glob="+q.Glob)
	}
	if strings.Contains(q.Pattern, "\n") {
		args = append(args, "--multiline")
	}
	// A run in the working directory gives short relative paths.
	target := q.show(q.Path)
	args = append(args, "--regexp="+q.Pattern, "--", target)
	cmd := exec.CommandContext(ctx, rg, args...)
	cmd.Dir = q.Dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return failf("%v", err)
	}
	if err := cmd.Start(); err != nil {
		return failf("%v", err)
	}
	c := &collector{limit: limit}
	br := bufio.NewReaderSize(out, 64<<10)
	for {
		line, ok, err := readLine(br)
		if err != nil || !ok {
			break
		}
		hit := false
		if name, rest, ok := strings.Cut(line, "\x00"); ok { // name, NUL, number, then : for a match or - around it
			n := strings.TrimLeft(rest, "0123456789")
			if n == "" || !q.allowed(q.abs(name)) {
				continue
			}
			hit = n[0] == ':'
			line = strings.TrimPrefix(name, "./") + n[:1] + rest
		}
		if !c.add(line, hit) {
			break
		}
	}
	_ = cmd.Process.Kill()
	_, _ = io.Copy(io.Discard, out)
	werr := cmd.Wait()
	if ctx.Err() != nil {
		return c.result("nothing found within 60 seconds", ctx.Err())
	}
	var ee *exec.ExitError
	if c.hits == 0 && errors.As(werr, &ee) && ee.ExitCode() == 2 {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return failf("%s", ClipLine(msg, 0))
		}
	}
	return c.result(q.none(), nil)
}

func (q Request) allowed(p string) bool { return q.Allow == nil || q.Allow(p) }

func (q Request) none() string {
	s := "no matches in " + q.show(q.Path)
	if q.show(q.Path) == "." {
		s = "no matches"
	}
	if !q.All {
		s += " (files git ignores were left out; set all to include them)"
	}
	return s
}

// files lists the files below root, relative to it, without what git ignores.
func files(ctx context.Context, root string, all bool, each func(rel string) bool) error {
	if !all {
		if rg, err := exec.LookPath("rg"); err == nil {
			return eachLine(ctx, root, each, rg, "--no-config", "--files", "--hidden", "--glob=!.git", "--null")
		}
		if git, err := exec.LookPath("git"); err == nil {
			check := exec.CommandContext(ctx, git, "rev-parse", "--is-inside-work-tree")
			check.Dir = root
			if check.Run() == nil {
				return eachLine(ctx, root, each, git, "-c", "safe.directory=*", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate")
			}
		}
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable parts are left out, like grep -s
		}
		if d.IsDir() {
			if p != root && (d.Name() == ".git" || !all && (d.Name() == "node_modules" || d.Name() == "__pycache__")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err == nil && !each(rel) {
			return filepath.SkipAll
		}
		return nil
	})
}

func eachLine(ctx context.Context, dir string, each func(string) bool, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	br := bufio.NewReader(out)
	for {
		s, err := br.ReadString(0)
		if s = strings.TrimSuffix(s, "\x00"); s != "" && !each(s) {
			break
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Process.Kill()
	_, _ = io.Copy(io.Discard, out)
	_ = cmd.Wait()
	return ctx.Err()
}

func searchNames(ctx context.Context, q Request, isDir bool, limit int) Result {
	if !isDir {
		return failf("%s is a file", q.show(q.Path))
	}
	want := q.Glob
	if want == "" {
		want = q.Pattern
	}
	match := func(string) bool { return true }
	if want != "" {
		if strings.ContainsAny(want, "*?[{") {
			re, err := globRegexp(want, q.IgnoreCase)
			if err != nil {
				return failf("%v", err)
			}
			match = re.MatchString
		} else {
			low := strings.ToLower(want)
			match = func(p string) bool { return strings.Contains(strings.ToLower(p), low) }
		}
	}
	type hit struct {
		path string
		mod  time.Time
	}
	var hits []hit
	part := ""
	if q.Glob != "" {
		part = strings.ToLower(q.Pattern)
	}
	err := files(ctx, q.Path, q.All, func(rel string) bool {
		if match(rel) && strings.Contains(strings.ToLower(rel), part) && q.allowed(filepath.Join(q.Path, rel)) {
			hits = append(hits, hit{path: rel})
		}
		return len(hits) < 200000
	})
	c := &collector{limit: limit}
	if len(hits) <= 20000 {
		for i := range hits {
			if st, err := os.Lstat(filepath.Join(q.Path, hits[i].path)); err == nil {
				hits[i].mod = st.ModTime()
			}
		}
	}
	// The newest first: that is most often the one meant.
	sort.SliceStable(hits, func(i, j int) bool {
		if !hits[i].mod.Equal(hits[j].mod) {
			return hits[i].mod.After(hits[j].mod)
		}
		return hits[i].path < hits[j].path
	})
	for _, h := range hits {
		if !c.add(q.show(filepath.Join(q.Path, h.path)), true) {
			break
		}
	}
	r := c.result(strings.Replace(q.none(), "no matches", "no files", 1), err)
	if c.full {
		r.Text += fmt.Sprintf("\n[%d files in all]", len(hits))
	}
	return r
}

// globRegexp turns a glob into an expression over slash paths. ** crosses folders. A glob with no
// slash is about the file name alone.
func globRegexp(g string, fold bool) (*regexp.Regexp, error) {
	var b strings.Builder
	if fold {
		b.WriteString("(?i)")
	}
	g = strings.TrimPrefix(g, "./")
	if strings.Contains(g, "/") {
		b.WriteString("^")
		g = strings.TrimPrefix(g, "/")
	} else {
		b.WriteString("(?:^|/)")
	}
	depth := 0
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth > 0 {
				depth--
				b.WriteString(")")
			} else {
				b.WriteString(`\}`)
			}
		case ',':
			if depth > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		case '[':
			j := strings.IndexByte(g[i+1:], ']')
			if j <= 0 {
				b.WriteString(`\[`)
				break
			}
			set := g[i+1 : i+1+j]
			if set[0] == '!' {
				set = "^" + set[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(set, `\`, `\\`) + "]")
			i += j + 1
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("the glob %q is not valid", g)
	}
	return re, nil
}

func searchWalk(ctx context.Context, q Request, isDir bool, limit int) Result {
	pat := q.Pattern
	if q.Literal {
		pat = regexp.QuoteMeta(pat)
	}
	if q.IgnoreCase {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return failf("the pattern is not a valid regular expression: %v. Set literal to search for it as it is", err)
	}
	var glob *regexp.Regexp
	if q.Glob != "" {
		if glob, err = globRegexp(strings.TrimPrefix(q.Glob, "!"), false); err != nil {
			return failf("%v", err)
		}
	}
	not := strings.HasPrefix(q.Glob, "!")
	c := &collector{limit: limit}
	one := func(p string) bool {
		f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return true
		}
		defer f.Close()
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			return true
		}
		br := bufio.NewReaderSize(f, 32<<10)
		if head, _ := br.Peek(8000); bytes.IndexByte(head, 0) >= 0 {
			return true
		}
		name, around := q.show(p), min(max(q.Context, 0), 20)
		var before []string
		after, last := 0, 0
		for n := 1; ; n++ {
			line, ok, err := readLine(br)
			if err != nil || !ok {
				return true
			}
			short := line
			if len(short) > 400 {
				short = strings.ToValidUTF8(short[:400], "") + " [line cut]"
			}
			if re.MatchString(line) {
				if around > 0 && last > 0 && n-len(before) > last+1 {
					c.b.WriteString("--\n")
				}
				for i, b := range before {
					if !c.add(fmt.Sprintf("%s-%d-%s", name, n-len(before)+i, b), false) {
						return false
					}
				}
				before = before[:0]
				if !c.add(fmt.Sprintf("%s:%d:%s", name, n, short), true) {
					return false
				}
				after, last = around, n
			} else if after > 0 {
				after--
				last = n
				if !c.add(fmt.Sprintf("%s-%d-%s", name, n, short), false) {
					return false
				}
			} else if around > 0 {
				if before = append(before, short); len(before) > around {
					before = before[1:]
				}
			}
		}
	}
	if !isDir {
		one(q.Path)
		return c.result(q.none(), nil)
	}
	var names []string
	ferr := files(ctx, q.Path, q.All, func(rel string) bool {
		if glob == nil || glob.MatchString(rel) != not {
			names = append(names, rel)
		}
		return true
	})
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(q.Path, n)
		if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() || !q.allowed(p) {
			continue // links are not followed, as ripgrep does
		}
		if ferr = ctx.Err(); ferr != nil || !one(p) {
			break
		}
	}
	return c.result(q.none(), ferr)
}
