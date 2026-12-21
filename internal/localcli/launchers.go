package localcli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// InstallLauncher points the terminal command at the installed Sol app binary.
// Only standard Sol installations publish shortcuts, and existing commands are never replaced.
func InstallLauncher(logf func(string, ...any)) {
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
		logf("Raygent terminal command unavailable: %v", err)
		return
	}
	if _, err := exec.LookPath("raygent"); err == nil {
		return
	}
	if err := os.Symlink(path, filepath.Join(bin, "raygent")); err != nil && !errors.Is(err, os.ErrExist) {
		logf("cannot install raygent terminal command: %v", err)
	}
}
