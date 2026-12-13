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
}

func (e *HostError) Unwrap() error { return e.Err }

func (e *HostError) Error() string {
	var se *sol.Error
	if e.Kind == KindDenied && errors.As(e.Err, &se) && strings.Contains(se.Message, "dial") {
		return "Sol has not allowed Raygent to reach your other devices (the dial permission), so " + e.Node +
			" can't be used. Reconnect Raygent to Sol and allow it; nothing runs on this device instead."
	}
	if e.Kind == KindDenied {
		return fmt.Sprintf("%s refused Raygent (%v); nothing runs on this device instead", e.Node, cause(e.Err))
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
