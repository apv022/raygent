package sandbox

import (
	"context"
	"errors"
	"os"

	"github.com/apv022/raygent/internal/proc"
)

// Host runs commands directly on this machine, as the owner's ordinary user (User) or as the
// user of a box made for Raygent (scripts/raygent-box.sh). There is no isolation: commands can
// touch every file their user can. docs/EXECUTION.md says when it is used.
type Host struct {
	// Dir is the private, node-local folder of the process keeper.
	Dir string
	// UID and GID, when UID > 0, are the user commands run as (the core runs as root in the
	// box and drops to this user for every command, with no capabilities).
	UID, GID int
	// Env is the environment for commands; nil means a minimal one
	// (PATH, HOME, LANG) so the core's own secrets are not inherited.
	Env []string

	login *loginEnv // the owner's own environment, looked up when first needed
}

var _ Runner = (*Host)(nil)

func (h *Host) Status() Status {
	switch {
	case !proc.Supported():
		return Status{Reason: proc.ErrUnsupported.Error()}
	case h.UID > 0:
		return Status{Available: true, Reason: "shell runs as its own user, without access to keys, rules or sessions"}
	}
	return Status{Available: true, Reason: "shell runs on this device as " + h.Name()}
}

func (h *Host) Mount(string) string { return HostMount }

func (h *Host) Box(context.Context, string) (proc.Box, error) {
	if h.Dir == "" {
		return nil, errors.New("the host shell has no folder for its keeper")
	}
	if os.Geteuid() == 0 && h.UID == 0 && h.login != nil {
		return nil, errors.New("the Host shell never runs as root")
	}
	env := h.Env
	switch {
	case env != nil:
	case h.login != nil:
		env = h.login.get()
	default:
		env = minimalEnv()
	}
	return &proc.HostBox{Dir: h.Dir, Environ: env, UID: h.UID, GID: h.GID}, nil
}

// Again is the box of a command that ran before Raygent restarted.
func (h *Host) Again(string, string) proc.Box {
	if h.Dir == "" {
		return nil
	}
	return &proc.HostBox{Dir: h.Dir, Environ: h.Env, UID: h.UID, GID: h.GID}
}

func minimalEnv() []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin:/system/bin"
	}
	env := []string{"PATH=" + path, "LANG=C.UTF-8"}
	for _, k := range []string{"HOME", "USER", "LOGNAME", "TMPDIR", "TZ"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
