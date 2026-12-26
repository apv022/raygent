// Package sandbox is the contract between the core's shell and the places its commands run in
// (internal/runner has the containers), and the host itself as such a place.
package sandbox

import (
	"context"

	"github.com/apv022/raygent/internal/proc"
)

// Status reports whether commands can run and how they are kept apart, for the UI.
type Status struct {
	Available bool
	Reason    string // why not, when not available
	Landlock  int    // Landlock ABI version, 0 if none
	NetNS     bool   // own network namespace
	RootFS    string // the root filesystem in use
}

// HostMount is what Mount answers when commands see this machine's own files.
const HostMount = "/"

// Runner is where Coder's commands run.
type Runner interface {
	Status() Status
	// Box is the place of one session's commands, checked and ready to connect to.
	Box(ctx context.Context, session string) (proc.Box, error)
	// Mount is the folder of this machine seen at /work in the box, or HostMount.
	Mount(session string) string
}
