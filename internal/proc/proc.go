// Package proc runs every shell command of Raygent: on the host and inside rootless Podman
// boxes, in the foreground, in the background and on a terminal.
//
// Each place commands run (a Box) has one keeper: this same binary, started beside the commands
// (inside the container for a container). The keeper owns the processes: it starts them, spools
// their output, records how they ended and stops whole trees. Raygent talks to it over one
// connection, so a command costs a few milliseconds and not a `podman exec`, and a command
// outlives the call, the turn and a restart of Raygent.
//
// On this side the Manager keeps a registry and a full log per process in a node-local folder,
// which no shell can reach.
//
// Invariants:
//   - Nothing here decides whether a command may run. Callers ask the rules first.
//   - Killing a client kills nothing. Processes are stopped by their keeper, tree and all.
//   - What a keeper reports from inside a container is data: sizes, ids and offsets are checked.
//   - A process whose end nobody saw is reported lost, never as finished.
package proc

import (
	"context"
	"errors"
	"io"
	"time"
)

// Box is a place commands run.
type Box interface {
	// Key names the box across restarts of Raygent.
	Key() string
	// Connect joins the box's keeper. With start false it must not start a container or keeper
	// that is not running, and returns ErrGone instead.
	Connect(ctx context.Context, start bool) (io.ReadWriteCloser, error)
	// Env is the environment commands start with; nil keeps the box's own.
	Env() []string
	// User is who commands run as when the keeper may switch (the host box); 0 keeps the user.
	User() (uid, gid int)
}

// ErrGone is returned when a box or its keeper is not running any more.
var ErrGone = errors.New("the box stopped, and its processes with it")

// ErrUnsupported is returned where keepers cannot run.
var ErrUnsupported = errors.New("commands cannot run on this system")

// Spec is a command to run.
type Spec struct {
	Session string
	// Command is a shell script: any number of lines, pipes, here-documents.
	Command string
	// Dir is the working directory; it must exist.
	Dir string
	// Env is added to the box's environment, and Unset taken away.
	Env   map[string]string
	Unset []string
	// PTY runs the command on a terminal of Cols x Rows.
	PTY        bool
	Cols, Rows int
	// Stdin is written first. Without OpenStdin the command then sees the end of its input.
	Stdin     []byte
	OpenStdin bool
	// SplitStderr also records stderr alone. The merged order can then differ slightly.
	SplitStderr bool
	// Timeout stops the command (background jobs); zero means no limit.
	Timeout time.Duration
	// ReadOnly denies every write to the file system, by the kernel (Landlock).
	ReadOnly bool
	// Label is what lists show, already redacted; empty means Command.
	Label string
}

// States of a process.
const (
	Running = "running"
	Exited  = "exited"
	Killed  = "killed"
	Lost    = "lost"
)

// Info describes a process.
type Info struct {
	ID       string    `json:"id"`
	Session  string    `json:"session"`
	Box      string    `json:"box"`
	Command  string    `json:"command"` // the label: redacted
	Dir      string    `json:"dir,omitempty"`
	State    string    `json:"state"`
	PTY      bool      `json:"pty,omitempty"`
	Split    bool      `json:"split,omitempty"`
	Pid      int       `json:"pid,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
	Signal   string    `json:"signal,omitempty"`
	Reason   string    `json:"reason,omitempty"` // why it was killed or lost
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	Bytes    int64     `json:"bytes"`
	// Children counts processes the command left running after it ended itself.
	Children int `json:"children,omitempty"`
	// Background is set once the command outlived the call that started it.
	Background bool `json:"background,omitempty"`
	// Reported is set once the model saw how it ended.
	Reported bool `json:"reported,omitempty"`
}

// Done reports whether the command itself has ended.
func (i Info) Done() bool { return i.State != Running }

// wire messages, shared by the keeper and the manager.

const protoVersion = 1

// frame types.
const (
	frameJSON = 'j'
	frameData = 'd'
)

const maxFrame = 64 << 20

type request struct {
	ID   int64  `json:"id"`
	Op   string `json:"op"`
	Proc string `json:"proc,omitempty"`

	Start  *startRequest `json:"start,omitempty"`
	Data   []byte        `json:"data,omitempty"`
	Signal string        `json:"signal,omitempty"` // INT, TERM, KILL, HUP
	Grace  int           `json:"grace,omitempty"`  // ms until KILL follows
	Reason string        `json:"reason,omitempty"`
	Cols   int           `json:"cols,omitempty"`
	Rows   int           `json:"rows,omitempty"`
	Offset int64         `json:"offset,omitempty"`
	ErrOff int64         `json:"err_offset,omitempty"`
	File   []byte        `json:"file,omitempty"`
	Limit  int           `json:"limit,omitempty"` // ms
}

type startRequest struct {
	Command     string            `json:"command"`
	Dir         string            `json:"dir"`
	BaseEnv     []string          `json:"base_env,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Unset       []string          `json:"unset,omitempty"`
	PTY         bool              `json:"pty,omitempty"`
	Cols        int               `json:"cols,omitempty"`
	Rows        int               `json:"rows,omitempty"`
	Stdin       []byte            `json:"stdin,omitempty"`
	OpenStdin   bool              `json:"open_stdin,omitempty"`
	SplitStderr bool              `json:"split_stderr,omitempty"`
	TimeoutMS   int64             `json:"timeout_ms,omitempty"`
	ReadOnly    bool              `json:"read_only,omitempty"`
	UID         int               `json:"uid,omitempty"`
	GID         int               `json:"gid,omitempty"`
}

// reply answers a request (ID set) or tells an event (ID zero, Proc set).
type reply struct {
	ID     int64        `json:"id,omitempty"`
	Error  string       `json:"error,omitempty"`
	Code   string       `json:"code,omitempty"`
	Proto  int          `json:"proto,omitempty"`
	Pid    int          `json:"pid,omitempty"`
	Procs  []procStatus `json:"procs,omitempty"`
	File   []byte       `json:"file,omitempty"`
	Proc   string       `json:"proc,omitempty"`
	Status *procStatus  `json:"status,omitempty"`
}

// procStatus is what the keeper knows about a process.
type procStatus struct {
	Proc     string    `json:"proc"`
	Pid      int       `json:"pid"`
	Ended    bool      `json:"ended"`
	Code     int       `json:"code"`
	Signal   string    `json:"signal,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	EndedAt  time.Time `json:"ended_at,omitzero"`
	Bytes    int64     `json:"bytes"`     // merged output so far
	ErrBytes int64     `json:"err_bytes"` // stderr alone, with SplitStderr
	Children int       `json:"children"`
	Gone     bool      `json:"gone"` // nothing of it is left and its output is complete
	// The state the script left behind, for the next command of the session.
	Dir   string            `json:"dir,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	Unset []string          `json:"unset,omitempty"`
}

// Codes of the errors a caller handles.
const (
	codeLandlock = "landlock"
	codeNoDir    = "no_dir"
)

// ErrNoDir is returned when the working directory does not exist.
var ErrNoDir = errors.New("working directory does not exist")

// ErrNoReadOnly is returned for a ReadOnly command where the kernel has no Landlock.
var ErrNoReadOnly = errors.New("this kernel cannot enforce a read-only command")
