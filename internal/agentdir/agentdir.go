// Package agentdir creates and describes the agent/ directory (spec section 8).
package agentdir

import (
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed all:template
var templates embed.FS

// Dirs are the subdirectories of agent/, created by Init.
var Dirs = []string{
	"memory",
	"rules",
	"schedules",
	"sessions",
	"skills",
	"skills-candidates",
	"skills-pending",
	"skills-archive",
	"metrics",
	"workspace",
	filepath.Join("workspace", ".outputs"),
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
