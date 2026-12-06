// Package sandbox runs `shell` commands in a fresh, locked-down process
// (spec section 5): an Alpine root filesystem, its own user, mount and network
// namespaces, Landlock, seccomp and resource limits. Network traffic leaves only
// through the core's egress proxy.
//
// This file is the contract the core codes against.
package sandbox

import (
	"context"
	"time"
)

// Request is one shell command.
type Request struct {
	Command string        // run with /bin/sh -c
	Dir     string        // working directory inside the sandbox, e.g. /workspace
	Timeout time.Duration // zero means the runner's default
	// Hand lists the handed-over folders granted to this session: name -> host path.
	// Each appears inside the sandbox at /hand/<name>.
	Hand map[string]string
	// Session is used to label egress connections back to their session.
	Session string
}

// Result is the outcome of a command.
type Result struct {
	Output   []byte // stdout and stderr interleaved, as a terminal would show them
	ExitCode int
	TimedOut bool
	Duration time.Duration
}

// Status reports what isolation is available, for the UI and for failing closed.
type Status struct {
	Available bool
	Reason    string // why not, when not available
	Landlock  int    // Landlock ABI version, 0 if none
	NetNS     bool   // own network namespace (else Landlock network rules)
	RootFS    string // the Alpine root filesystem in use
}

// Runner runs shell commands.
type Runner interface {
	Run(ctx context.Context, r Request) (Result, error)
	Status() Status
}
