package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"time"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/sol/sdk/go/sol"
)

// ModelSetup is deliberately separate from actions, chat, tools and generic settings.
// No role selection, arbitrary key reference, sign-in token or settings patch.
type ModelSetup struct {
	API string `json:"api,omitempty"`
	// Provider is openai, anthropic or google; empty goes by the endpoint.
	Provider        string `json:"provider,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	Device          string `json:"device"`
	BaseURL         string `json:"base_url"`
	Model           string `json:"model"`
	Key             string `json:"key"`
	Reuse           bool   `json:"reuse"`
}

const ModelCapability = "runner-model-v1"

type ModelHost interface {
	AllowModelSetup(context.Context, sol.Caller, string) bool
	StoreModel(context.Context, sol.Caller, ModelSetup) bool
}

type receipt struct {
	Device   string `json:"device"`
	Saved    bool   `json:"saved"`
	Protocol bool   `json:"protocol,omitempty"`
	// Providers: the runner knows Anthropic's and Gemini's own APIs. An older one would save
	// such an endpoint as an OpenAI-compatible one, so it is not sent the key.
	Providers bool `json:"providers,omitempty"`
}

// Bind the physical destination on the same authenticated stream before
// transmitting a credential. Old runners see only a capability and device ID.
func SendModel(ctx context.Context, dial DialFunc, in ModelSetup) bool {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	dec := json.NewDecoder(io.LimitReader(conn, 4096))
	var ready, done receipt
	return in.Device != "" && writeLine(conn, request{M: ModelCapability, Device: in.Device}) == nil &&
		dec.Decode(&ready) == nil && ready.Device == in.Device && !ready.Saved &&
		(ready.Protocol || (in.API == "" && in.ReasoningEffort == "")) &&
		(ready.Providers || (in.Provider == "" && config.NativeProvider(in.BaseURL) == "")) &&
		writeLine(conn, in) == nil && dec.Decode(&done) == nil && done.Saved && done.Device == in.Device
}

func receiveModel(ctx context.Context, conn net.Conn, br *bufio.Reader, host ModelHost, caller sol.Caller, id string) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if id == "" || caller.Device == "" || caller.Person == "" || caller.Device == id || !host.AllowModelSetup(ctx, caller, id) {
		return
	}
	if writeLine(conn, receipt{Device: id, Protocol: true, Providers: true}) != nil {
		return
	}
	var in ModelSetup
	dec := json.NewDecoder(io.LimitReader(br, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Device != id {
		return
	}
	writeLine(conn, receipt{Device: id, Saved: host.StoreModel(ctx, caller, in)})
}

// RunnerPlan never receives an endpoint, issuer, key, token or role.
const PlanCapability = "runner-chatgpt-v1"

type PlanRequest struct {
	Device  string `json:"device"`
	Op      string `json:"op"`
	Model   string `json:"model,omitempty"`
	Account string `json:"account,omitempty"`
}
type PlanState struct {
	Device   string           `json:"device"`
	Provider string           `json:"provider"`
	Main     string           `json:"main"`
	Source   string           `json:"source"`
	Restore  bool             `json:"restore"`
	Store    string           `json:"store"`
	Account  string           `json:"account,omitempty"`
	Email    string           `json:"email,omitempty"`
	Status   string           `json:"status"`
	Models   []chatgpt.Choice `json:"models,omitempty"`
}
type PlanHost interface {
	ManagePlan(context.Context, sol.Caller, PlanRequest) (PlanState, bool)
}

func (c *Client) RunnerPlan(ctx context.Context, q PlanRequest) (PlanState, bool) {
	var out PlanState
	err := c.call(ctx, request{M: PlanCapability, Plan: &q}, &out)
	return out, err == nil && q.Device != "" && q.Device == out.Device
}
