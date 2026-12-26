package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

const liveCapability = "runner-live-v1"

type liveHost interface {
	AllowModelSetup(context.Context, sol.Caller, string) bool
	AcceptLive(context.Context, sol.Caller, string, string) (string, bool)
}
type liveMessage struct {
	Device string `json:"device"`
	SDP    string `json:"sdp,omitempty"`
	Paid   bool   `json:"paid,omitempty"`
}

// ExchangeLive verifies the exact runner on the same authenticated connection
// before sending ICE credentials. Never retry an ambiguous paid negotiation.
func ExchangeLive(ctx context.Context, dial DialFunc, id, sdp string) (string, bool) {
	if dial == nil || id == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 23*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return "", false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	dec := json.NewDecoder(io.LimitReader(conn, 270<<10))
	dec.DisallowUnknownFields()
	var ready, answer liveMessage
	if writeLine(conn, request{M: liveCapability, Device: id}) != nil ||
		dec.Decode(&ready) != nil || ready != (liveMessage{Device: id}) ||
		writeLine(conn, liveMessage{Device: id, SDP: sdp, Paid: true}) != nil ||
		dec.Decode(&answer) != nil || answer.Device != id || answer.SDP == "" {
		return "", false
	}
	return answer.SDP, true
}

func receiveLive(ctx context.Context, conn net.Conn, br *bufio.Reader, host liveHost, caller sol.Caller, id string) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if id == "" || !host.AllowModelSetup(ctx, caller, id) || writeLine(conn, liveMessage{Device: id}) != nil {
		return
	}
	var offer liveMessage
	dec := json.NewDecoder(io.LimitReader(br, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&offer) != nil || offer.Device != id || !offer.Paid {
		return
	}
	go func() { _, _ = io.Copy(io.Discard, br); cancel() }()
	if answer, ok := host.AcceptLive(ctx, caller, id, offer.SDP); ok {
		writeLine(conn, liveMessage{Device: id, SDP: answer})
	}
}
