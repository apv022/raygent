package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/apv022/sol/sdk/go/sol"
)

// Kinds of HostError, for the UI: permission and reachability need different fixes, and
// neither may look like an empty history.
const (
	KindDenied      = "denied"      // Sol or the host refused (e.g. Raygent lacks the dial scope)
	KindUnavailable = "unavailable" // the device is offline, unknown, or its agent is not running
)

// HostError is a failure to reach the agent on the chosen device. Nothing runs on this device
// instead.
type HostError struct {
	Kind string
	Node string
	Err  error
	// Say, when set, is the whole sentence (a client with no runner to use has no node to name).
	Say string
}

func (e *HostError) Unwrap() error { return e.Err }

func (e *HostError) Error() string {
	if e.Say != "" {
		return e.Say
	}
	var se *sol.Error
	if e.Kind == KindDenied && errors.As(e.Err, &se) && strings.Contains(se.Message, "dial") {
		return "Sol has not allowed Raygent to reach your other devices (the dial permission), so " + e.Node +
			" can't be used. Reconnect Raygent to Sol and allow it; nothing runs on this device instead."
	}
	if e.Kind == KindDenied {
		return fmt.Sprintf("%s refused Raygent (%v); nothing runs on this device instead", e.Node, cause(e.Err))
	}
	// What Sol on the host says when it was reached but Raygent isn't there to answer. The
	// phone showed this as "the laptop doesn't support streams": Sol's dial answers
	// "app does not accept streams" when its app list has no `raygent` (not installed there, or
	// only the retired bundled copy), and "app raygent is not running" when it is installed
	// but stopped. Both are fixed on the host, not by retrying here.
	msg := strings.ToLower(cause(e.Err))
	switch {
	case strings.Contains(msg, "does not accept streams"):
		return fmt.Sprintf("Raygent is not installed on %s: its Sol has no Raygent app to answer. Install the separate Raygent app there (sol app install) and open it once, then try again. Nothing runs on this device instead.", e.Node)
	case strings.Contains(msg, "is not running") && strings.Contains(msg, "app "):
		return fmt.Sprintf("Raygent is installed on %s but not running. Open Raygent there, then try again. Nothing runs on this device instead.", e.Node)
	}
	return fmt.Sprintf("the agent on %s is not reachable (%v); nothing runs on this device instead", e.Node, cause(e.Err))
}

// cause is err's message without Sol's "sol: code:" prefix.
func cause(err error) string {
	var se *sol.Error
	if errors.As(err, &se) && se.Message != "" {
		return se.Message
	}
	return err.Error()
}

// hostErr classifies a dial failure to node.
func hostErr(node string, err error) error {
	if err == nil {
		return nil
	}
	var he *HostError
	if errors.As(err, &he) {
		return err
	}
	kind := KindUnavailable
	var se *sol.Error
	if errors.As(err, &se) && (se.Code == "forbidden" || se.Code == "unauthorized") || errors.Is(err, sol.ErrUnauthorized) {
		kind = KindDenied
	}
	return &HostError{Kind: kind, Node: node, Err: err}
}

// Kind is err's HostError kind, or "" when err is not about reaching the host.
func Kind(err error) string {
	var he *HostError
	if errors.As(err, &he) {
		return he.Kind
	}
	var ne net.Error
	if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) {
		return KindUnavailable
	}
	return ""
}
