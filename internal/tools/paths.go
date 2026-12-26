package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/apv022/raygent/internal/config"
)

// ResolvePath turns a path from the model into the absolute, symlink-free path
// that rules match and the tool acts on. A relative path is taken relative to
// base. Symlinks are resolved on the longest prefix that exists; the rest, which
// does not exist yet (a file about to be written), is appended and cleaned.
//
// ".." is resolved by the filesystem walk, not lexically, so "link/.." means the
// parent of the link's target, as the kernel would see it.
func ResolvePath(base, p string) (string, error) {
	if p == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	if !filepath.IsAbs(p) {
		// Plain concatenation: filepath.Join would clean ".." lexically.
		p = base + string(filepath.Separator) + p
	}
	existing, rest := p, []string(nil)
	for {
		r, err := filepath.EvalSymlinks(existing)
		if err == nil {
			parts := append([]string{r}, rest...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		// A missing component, or a regular file used as a directory: step up and
		// let the tool's own operation report the error.
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return "", fmt.Errorf("resolve %s: %w", p, err)
		}
		// A dangling symlink exists but does not resolve. Writing through it would
		// create its target, a path the rules never saw, so refuse it.
		if _, lerr := os.Lstat(existing); lerr == nil {
			return "", fmt.Errorf("resolve %s: %s is a dangling symlink", p, existing)
		}
		parent, last := filepath.Split(strings.TrimRight(existing, string(filepath.Separator)))
		if parent == "" || parent == existing {
			return "", fmt.Errorf("resolve %s: no existing prefix", p)
		}
		rest = append([]string{last}, rest...)
		existing = parent
	}
}

// protectedWrite are the agent/ entries the file tools never write (a hard floor,
// spec section 6). The rules engine enforces this too; checking here as well
// means a bug in one layer is not enough to rewrite the rules.
var protectedWrite = []string{"rules", "skills", "schedules", "sessions", "AGENT.md", "config.toml",
	// The engine's own state beside them.
	"agent.lock", "batches", "chat-access.toml", "coder-projects", "daily-planning", "metrics", "native-coding", "recipe-approvals", "sol-batches"}

// checkWritable refuses paths under the protected parts of agentDir.
func checkWritable(agentDir, path string) error {
	for _, p := range protectedWrite {
		if within(filepath.Join(agentDir, p), path) {
			return fmt.Errorf("refused: the file tools never write %s (hard floor)", filepath.Join("agent", p))
		}
	}
	return nil
}

// checkSolFiles refuses a change to Raygent's own folder through the Files app. The shell and the
// file tools cannot change the rules, AGENT.md, config.toml (which names programs to start) or the
// skills there, and an app action must not be the way around that. Only Workspace is open.
func (c *Config) checkSolFiles(action string, args json.RawMessage) error {
	if !strings.HasPrefix(action, "files.") {
		return nil
	}
	drive := config.SolDrive()
	brains := []string{"raygent"}
	if rel, err := filepath.Rel(drive, c.AgentDir); drive != "" && err == nil && filepath.IsLocal(rel) && rel != "." {
		brains = append(brains, strings.ToLower(filepath.ToSlash(rel)))
	}
	var in map[string]any
	if json.Unmarshal(args, &in) != nil {
		return nil // not a call that can run
	}
	inside := func(v any) bool {
		p, ok := v.(string)
		if !ok {
			return false
		}
		p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
		if drive != "" {
			p = strings.TrimPrefix(p, filepath.ToSlash(drive))
		}
		p = strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/SolDrive")
		p = strings.ToLower(strings.TrimPrefix(path.Clean("/"+p), "/"))
		for _, b := range brains {
			if within(b, p) && !strings.HasPrefix(p, b+"/workspace/") {
				return true
			}
		}
		return false
	}
	for k, v := range in {
		if k == "text" || k == "note" {
			continue
		}
		list, _ := v.([]any)
		for _, x := range append(list, v) {
			if inside(x) {
				return fmt.Errorf("%s never changes Raygent's own folder (hard floor). Its rules, instructions and skills are the owner's to edit; Raygent/Workspace is free to use", action)
			}
		}
	}
	return nil
}

// checkReadable refuses the secrets file and /run/secrets (a hard floor).
func checkReadable(secretsPath, path string) error {
	if within("/run/secrets", path) {
		return errors.New("refused: read never returns /run/secrets (hard floor)")
	}
	if secretsPath != "" {
		if r, err := ResolvePath("/", secretsPath); err == nil && r == path {
			return errors.New("refused: read never returns the secrets file (hard floor)")
		}
	}
	return nil
}

// within reports whether path is dir or inside it. Both must be clean and absolute.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
