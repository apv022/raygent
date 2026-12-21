package localcli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Launchers creates names pointing to Sol's installed binary, not a second executable.
// Only standard Sol installations publish shortcuts, and existing commands are never replaced.
func Launchers(logf func(string, ...any)) {
	if runtime.GOOS != "linux" {
		return
	}
	data := os.Getenv("SOL_APP_DATA")
	if !filepath.IsAbs(data) || filepath.Base(data) != "raygent" || filepath.Base(filepath.Dir(data)) != "appdata" {
		return
	}
	path := filepath.Join(filepath.Dir(filepath.Dir(data)), "apps", "raygent", "raygent")
	st, err := os.Stat(path)
	if err != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if current, err := os.Stat(exe); err != nil || !os.SameFile(current, st) {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		logf("Raygent terminal launchers unavailable: %v", err)
		return
	}
	for _, name := range []string{"raygent", "agent"} {
		if _, err := exec.LookPath(name); err == nil {
			continue
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil && !errors.Is(err, os.ErrExist) {
			logf("cannot install terminal launcher %s: %v", name, err)
		}
	}
}
