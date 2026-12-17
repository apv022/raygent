// Package agentdir creates and describes the agent/ directory (spec section 8).
package agentdir

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed all:template
var templates embed.FS

// Dirs are the subdirectories of agent/ (the brain, which may sync), created by Init.
var Dirs = []string{
	"memory",
	"rules",
	"schedules",
	"skills",
	"skills-candidates",
	"skills-pending",
	"skills-archive",
}

// StateDirs are the node-local subdirectories, created by InitState.
var StateDirs = []string{
	"sessions",
	"metrics",
	"workspace",
	filepath.Join("workspace", ".outputs"),
}

// InitState creates the node-local state directory.
func InitState(dir string) error {
	var created []string
	for _, d := range append([]string{""}, StateDirs...) {
		if err := mkdir(filepath.Join(dir, d), &created); err != nil {
			return err
		}
	}
	return nil
}

// Init creates dir with its subdirectories and starter files. It never overwrites
// a file that exists, so running it again is safe. It returns the paths it created.
func Init(dir string) ([]string, error) {
	var created []string
	if err := mkdir(dir, &created); err != nil {
		return created, err
	}
	for _, d := range Dirs {
		if err := mkdir(filepath.Join(dir, d), &created); err != nil {
			return created, err
		}
	}
	err := fs.WalkDir(templates, "template", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("template", p)
		if err != nil || rel == "." {
			return err
		}
		dst := filepath.Join(dir, rel)
		if d.IsDir() {
			return mkdir(dst, &created)
		}
		body, err := templates.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := f.Write(body); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		created = append(created, dst)
		return nil
	})
	return created, err
}

func mkdir(p string, created *[]string) error {
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return err
	}
	*created = append(*created, p+string(filepath.Separator))
	return nil
}

// InitSecrets creates an empty secrets file with mode 0600 in a 0700 directory,
// unless one exists. It reports whether it created the file.
func InitSecrets(path string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, werr := f.WriteString("# Node-local secrets. Never synced, never mounted into the sandbox.\n# Keep this file mode 600.\n\n[keys]\n# openai = \"sk-...\"\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return true, werr
}

// Hashes of the first starter ruleset (default-deny), which UpgradeRules replaces when the
// owner never edited it.
const (
	oldDefaultSHA = "f22d9e185257065f960cbbef9fabe7fb20a0525ed459ced7bfa9d31b7d667ea1"
	oldTestsSHA   = "93c7b23cfe7e5c302f9c8522326767f3e934675a14b9fa84c4ede0c9fcfcf7b9"
)

// UpgradeRules replaces rules/default.toml and rules/tests.toml with the current starter
// ruleset when both are exactly the first one, untouched. It reports whether it did.
func UpgradeRules(dir string) (bool, error) {
	same := func(name, sum string) bool {
		b, err := os.ReadFile(filepath.Join(dir, "rules", name))
		if err != nil {
			return false
		}
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:]) == sum
	}
	if !same("default.toml", oldDefaultSHA) || !same("tests.toml", oldTestsSHA) {
		return false, nil
	}
	for _, name := range []string{"tests.toml", "default.toml"} {
		b, err := templates.ReadFile("template/rules/" + name)
		if err != nil {
			return false, err
		}
		if err := os.WriteFile(filepath.Join(dir, "rules", name), b, 0o644); err != nil {
			return false, err
		}
	}
	return true, nil
}

// brainEntries are what CopyBrain carries over: everything of agent/ that is not node state.
var brainEntries = []string{"AGENT.md", "config.toml", "memory", "rules", "schedules", "skills", "skills-candidates", "skills-pending", "skills-archive"}

// CopyBrain copies the brain from an old single agent directory into a new brain directory
// (the move to SolDrive), when the new one has no config.toml yet and the old one has. It never
// deletes; it leaves BRAIN-MOVED.txt in the old directory. It reports whether it copied.
func CopyBrain(from, to string) (bool, error) {
	if from == to {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(to, "config.toml")); err == nil {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(from, "config.toml")); err != nil {
		return false, nil
	}
	for _, e := range brainEntries {
		src := filepath.Join(from, e)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(from, p)
			dst := filepath.Join(to, rel)
			if d.IsDir() {
				return os.MkdirAll(dst, 0o755)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return os.WriteFile(dst, b, 0o644)
		})
		if err != nil {
			return false, err
		}
	}
	note := "Raygent's brain (AGENT.md, config.toml, memory, skills, rules) now lives in\n" + to + "\nso it syncs to your other devices. The copies here are no longer read.\nSessions and metrics stay here, on this device.\n"
	_ = os.WriteFile(filepath.Join(from, "BRAIN-MOVED.txt"), []byte(note), 0o644)
	return true, nil
}

// UpgradeInstructions appends only the new guidance. A local marker lets
// the owner edit or remove it later without the next launch restoring it.
func UpgradeInstructions(dir, state string) error {
	marker := filepath.Join(state, ".workbox-instructions-v1")
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	b, err := root.ReadFile("AGENT.md")
	if err != nil {
		return err
	}
	starter, _ := templates.ReadFile("template/AGENT.md")
	i := strings.Index(string(starter), "- Before installing")
	if i < 0 {
		return fmt.Errorf("missing installation guidance in template")
	}
	line, _, _ := strings.Cut(string(starter[i:]), "\n")
	rule := line + "\n"
	if !strings.Contains(string(b), strings.TrimSpace(rule)) {
		f, err := root.OpenFile("AGENT.md", os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString("\n" + rule)
		if e := f.Close(); err != nil {
			return err
		} else if e != nil {
			return e
		}
	}
	return os.WriteFile(marker, nil, 0600)
}
