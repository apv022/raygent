package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/learn"
)

// Only explicitly supplied Markdown conventions. Never traverse configuration,
// plugin directories, databases, conversation history or links.
func importPlan(args []string, env Env) error {
	if len(args) != 1 {
		return usageError{"import-plan needs one OpenCode directory"}
	}
	fi, err := os.Lstat(args[0])
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("choose a plain local directory")
	}
	root, err := os.OpenRoot(args[0])
	if err != nil {
		return err
	}
	defer root.Close()
	fmt.Fprintln(env.Stdout, "Dry run · local Markdown only. No writes, execution, rules or permission imports.")
	clean := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}(?:\.md)?$`)
	skip := regexp.MustCompile(`(?i)(credential|private|password|secret|token|auth|session|history|transcript|\.log|^logs?\.md|^[[:space:]]*(permission|allow|deny|tools|plugin)s?\s*:)`)
	forbidden := regexp.MustCompile(`(?i)^\s*(permission|allow|deny|tools|plugin)s?\s*:`)
	inspect := func(p, kind string) {
		st, e := root.Lstat(p)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 || skip.MatchString(filepath.Base(p)) || skip.MatchString(filepath.Base(filepath.Dir(p))) || learn.Sensitive(p) {
			return
		}
		f, e := root.Open(p)
		if e != nil {
			return
		}
		b, e := io.ReadAll(io.LimitReader(f, (64<<10)+1))
		f.Close()
		if e != nil || len(b) > 64<<10 || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 || learn.Sensitive(string(b)) {
			return
		}
		for _, line := range strings.Split(string(b), "\n") {
			if forbidden.MatchString(line) {
				return
			}
		}
		fmt.Fprintf(env.Stdout, "%s → review %s (%d bytes)\n", p, kind, len(b))
	}
	inspect("AGENTS.md", "standing instructions")
	for _, folder := range []string{"notes", "skills"} {
		fi, e := root.Lstat(folder)
		if e != nil || !fi.IsDir() {
			continue
		}
		d, e := root.Open(folder)
		if e != nil {
			continue
		}
		entries, _ := d.ReadDir(501)
		d.Close()
		if len(entries) > 500 {
			return fmt.Errorf("select a smaller directory (500 entries per folder)")
		}
		for _, entry := range entries {
			if !clean.MatchString(entry.Name()) {
				continue
			}
			p := filepath.Join(folder, entry.Name())
			if folder == "skills" && entry.IsDir() {
				inspect(filepath.Join(p, "SKILL.md"), "skill draft")
			}
			if folder == "notes" && strings.HasSuffix(p, ".md") {
				inspect(p, "project or system facts")
			}
		}
	}
	fmt.Fprintln(env.Stdout, "No files imported. Review facts and procedures manually before saving.")
	return nil
}
