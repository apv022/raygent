package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// User is the Host of this device's ordinary user: the same account, permissions, PATH and
// command line tools as a terminal the owner opens there. It is nil, with the reason, where
// there is no ordinary user: Raygent never runs the owner's work as root.
func User(dir string) (*Host, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("Raygent runs as root here, and the Host shell never does. Run Raygent as your normal user")
	}
	return &Host{Dir: dir, login: &loginEnv{}}, nil
}

// Name is the account commands run as.
func (h *Host) Name() string {
	if h.UID > 0 {
		if u, err := user.LookupId(fmt.Sprint(h.UID)); err == nil {
			return u.Username
		}
		return fmt.Sprint("user ", h.UID)
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}

// loginEnv is the environment of the owner's login shell. Raygent itself often starts from a
// service manager with a bare one, where the owner's own tools are not on PATH.
type loginEnv struct {
	mu    sync.Mutex
	env   []string
	taken time.Time
}

const loginEnvAge = 10 * time.Minute

func (l *loginEnv) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.env == nil || time.Since(l.taken) > loginEnvAge {
		l.env, l.taken = userEnv(shellEnv), time.Now()
	}
	return slices.Clone(l.env)
}

// sessionVars let a command reach the user's own session: systemd --user, D-Bus, the desktop.
var sessionVars = []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "TMPDIR", "TZ", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP", "SSH_AUTH_SOCK"}

// userEnv is the environment of the owner's commands: their login shell's, asked for with
// nothing of Raygent's own in it, and the ways into their session.
func userEnv(ask func([]string) map[string]string) []string {
	vars := map[string]string{"PATH": os.Getenv("PATH")}
	for _, k := range sessionVars {
		if v := os.Getenv(k); v != "" {
			vars[k] = v
		}
	}
	if u, err := user.Current(); err == nil {
		for k, v := range map[string]string{"HOME": u.HomeDir, "USER": u.Username, "LOGNAME": u.Username} {
			if vars[k] == "" {
				vars[k] = v
			}
		}
	}
	if vars["PATH"] == "" {
		vars["PATH"] = "/usr/local/bin:/usr/bin:/bin"
	}
	if vars["LANG"] == "" && vars["LC_ALL"] == "" {
		vars["LANG"] = "C.UTF-8"
	}
	if runtime.GOOS == "linux" {
		if vars["XDG_RUNTIME_DIR"] == "" {
			if d := fmt.Sprintf("/run/user/%d", os.Getuid()); isDir(d) {
				vars["XDG_RUNTIME_DIR"] = d
			}
		}
		if d := vars["XDG_RUNTIME_DIR"]; vars["DBUS_SESSION_BUS_ADDRESS"] == "" && d != "" {
			if _, err := os.Stat(filepath.Join(d, "bus")); err == nil {
				vars["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + filepath.Join(d, "bus")
			}
		}
	}
	for k, v := range ask(list(vars)) {
		if k == "" || strings.HasPrefix(k, "RAYGENT_") || strings.HasPrefix(k, "SOL_APP") || k == "SOL_API" || k == "_" || k == "SHLVL" || k == "PWD" || k == "OLDPWD" {
			continue
		}
		vars[k] = v
	}
	// Where tools the user installs for themselves usually land.
	have := filepath.SplitList(vars["PATH"])
	for _, d := range []string{".local/bin", "bin", "go/bin", ".cargo/bin"} {
		if d = filepath.Join(vars["HOME"], d); isDir(d) && !slices.Contains(have, d) {
			have = append(have, d)
		}
	}
	if d := "/usr/local/go/bin"; isDir(d) && !slices.Contains(have, d) {
		have = append(have, d)
	}
	vars["PATH"] = strings.Join(have, string(filepath.ListSeparator))
	return list(vars)
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func list(vars map[string]string) []string {
	out := make([]string, 0, len(vars))
	for k, v := range vars {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// shellEnv asks the user's login shell what its commands would see. A shell that is slow,
// broken or not a POSIX one answers nothing, and the defaults stand.
func shellEnv(env []string) map[string]string {
	shell := "/bin/bash"
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "SHELL="); ok {
			shell = v
		}
	}
	switch filepath.Base(shell) {
	case "bash", "zsh", "sh", "dash", "ksh":
	default:
		shell = "/bin/sh"
	}
	flags := "-lc"
	if b := filepath.Base(shell); b == "bash" || b == "zsh" {
		flags = "-ilc" // many put PATH in the file only an interactive shell reads
	}
	const mark = "\x00raygent-env\x00"
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, shell, flags, `printf '\0raygent-env\0'; env -0; printf '\0raygent-env\0'`)
	cmd.Env = env
	ownSession(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	_ = cmd.Run()
	_, rest, ok := strings.Cut(out.String(), mark)
	body, _, whole := strings.Cut(rest, mark)
	if !ok || !whole {
		return nil
	}
	got := map[string]string{}
	for _, kv := range strings.Split(body, "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok && !strings.HasPrefix(k, "BASH_FUNC_") {
			got[k] = v
		}
	}
	return got
}
