// Package remote lets one device run its agent for another, over Sol (the "one brain, many
// screens" of Sol's agent design): the phone shows the desktop's sessions and sends it prompts,
// and the desktop does the work, with its shell, files and keys.
//
// The host serves Handler at Path inside its Sol app; Sol delivers a Dial from one of the
// person's own devices there as a sol-stream. Each stream carries one request as a JSON line
// and its answer; an "events" request instead streams the session's events, one per line, until
// the caller hangs up. The client (Client) implements core.Core, so the UI does not change.
package remote

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/apv022/raygent/internal/coding"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/planning"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/workspace"
	"github.com/apv022/sol/sdk/go/sol"
)

// errNoWorkspaces is what a host without working-folder support answers; a client also maps an
// older host's "unknown request" to it.
var errNoWorkspaces = errors.New("the agent on that device can't show its working folder yet (update Raygent there)")

// errNoProcesses is what a host without lasting commands answers.
var errNoProcesses = errors.New("the agent on that device can't show running commands yet (update Raygent there)")

// errNoAccess is what a host without Chat access levels answers.
var errNoAccess = errors.New("the runner can't show or set Chat access yet (update Raygent there)")

// errNoArchive is what a host without archiving answers.
var errNoArchive = errors.New("the agent on that device can't archive chats yet (update Raygent there)")

// Path is where a host listens for dials.
const Path = "/_raygent/remote"

type request struct {
	Zone         string                `json:"zone,omitempty"`
	Jobs         *jobs.Request         `json:"jobs,omitempty"`
	Automation   *jobs.Action          `json:"automation,omitempty"`
	Daily        *planning.Request     `json:"daily,omitempty"`
	Deletion     *core.DeleteOptions   `json:"deletion,omitempty"`
	Folder       *runner.FolderRequest `json:"folder,omitempty"`
	Plan         *PlanRequest          `json:"plan,omitempty"`
	Correction   *learn.Correction     `json:"correction,omitempty"`
	RequestID    string                `json:"request_id,omitempty"`
	Device       string                `json:"device,omitempty"`
	VoiceBinding string                `json:"voice_binding,omitempty"`
	Voice        *voice.Request        `json:"voice,omitempty"`
	Coding       *coding.Request       `json:"coding,omitempty"`
	M            string                `json:"m"`
	ID           core.SessionID        `json:"id,omitempty"`
	Text         string                `json:"text,omitempty"`
	After        int64                 `json:"after,omitempty"`
	New          *core.NewSession      `json:"new,omitempty"`
	ConfirmA     core.Answer           `json:"answer,omitempty"`
	ConfirmI     string                `json:"confirm,omitempty"`
	Art          *artReq               `json:"art,omitempty"`
	Grants       []string              `json:"grants,omitempty"`
	Change       *core.AccessChange    `json:"change,omitempty"`
	Process      *core.ProcessQuery    `json:"process,omitempty"`
	Max          int                   `json:"max,omitempty"`
}

type answer struct {
	R json.RawMessage `json:"r,omitempty"`
	E string          `json:"e,omitempty"`
}

// Handler serves the agent c to the person's own devices, at Path in the Sol app.
func Handler(c core.Core) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, caller, err := sol.AcceptStream(w, r)
		if err != nil {
			return
		}
		ServeConn(r.Context(), c, conn, caller)
	}
}

// Limit one request without allocating megabytes for a normal small command
// or discarding bytes buffered beyond the request's closing newline.
func readRequest(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > 2<<20 {
			return nil, errors.New("request too large")
		}
		if len(line) == 0 && err != bufio.ErrBufferFull {
			return chunk, err
		}
		line = append(line, chunk...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}

// ServeConn answers one request on a dialed stream and closes it.
func ServeConn(ctx context.Context, c core.Core, conn net.Conn, caller sol.Caller) {
	serveConn(ctx, c, conn, caller, false)
}

// ServeLocalConn is only for the app's private, same-user Unix listener. Do not
// forward peer RPCs (or setup/credential operations) through this transport.
func ServeLocalConn(ctx context.Context, c core.Core, conn net.Conn) {
	serveConn(ctx, c, conn, sol.Caller{}, true)
}

// A distinct method prevents an older peer from synthesizing the wrong voice
// or buffering a whole WAV in an RPC response.
const streamSpeech = "speech-pcm-v1"
const terminalVoice = "terminal-voice-v1"

func (q request) streamsPCM() bool {
	return q.M == streamSpeech || q.M == terminalVoice && q.Voice != nil && q.Voice.Op == "speak"
}

// Only the private, same-user endpoint may read/change the client's
// preference and speak on its selected runner. Never forward a binding
// to a peer or allow general voice requests on this socket.
func validTerminalVoice(q *voice.Request, binding string) bool {
	if q == nil || q.Preview || q.Fallback || len(q.WAV) != 0 || len(q.Terms) != 0 {
		return false
	}
	if q.Op == "status" {
		return q.Text == "" && binding == "" && q.Selection.Model == "" && q.Selection.Voice == ""
	}
	return binding != "" && q.Selection.Known() &&
		(q.Op == "select" && q.Text == "" || q.Op == "speak" && voice.ValidText(q.Text))
}

func serveConn(ctx context.Context, c core.Core, conn net.Conn, caller sol.Caller, local bool) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	line, err := readRequest(br) // read first: a refusal written over an unread request can stall
	if err != nil {
		return
	}
	if !local && (!caller.Self || caller.IsAgent()) {
		writeLine(conn, answer{E: "only your own devices can use this agent"})
		return
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		writeLine(conn, answer{E: "bad request"})
		return
	}
	ctx = core.WithZone(ctx, req.Zone)
	if !local && req.M == "confirm" && strings.HasPrefix(req.ConfirmI, "follow-") {
		admin, ok := c.(interface {
			AllowFollowUp(context.Context, sol.Caller) bool
		})
		if !ok || !admin.AllowFollowUp(ctx, caller) {
			writeLine(conn, answer{E: "only a paired administrator can approve a schedule"})
			return
		}
	}
	if req.M == "jobs" || req.M == "automations" {
		if len(line) > 16384 {
			writeLine(conn, answer{E: "request too large"})
			return
		}
		if req.M == "automations" {
			writeLine(conn, automationRequest(ctx, c, caller, local, req.Automation))
			return
		}
		writeLine(conn, jobRequest(ctx, c, caller, local, req.Jobs))
		return
	}
	if local {
		_ = conn.SetReadDeadline(time.Time{})
		switch req.M {
		case "hello", "node", "events", "sessions", "session", "prompt", "prompt-receipt", "wait",
			"cancel", "confirm", "access", "access-set", "chat-model", "chat-effort", "chat-compress", "grant_status", "grant", "sol-view", "offer":
		case terminalVoice:
			if len(line) > 16384 || !validTerminalVoice(req.Voice, req.VoiceBinding) {
				writeLine(conn, answer{E: "invalid terminal voice request"})
				return
			}
			req.Voice.Binding = req.VoiceBinding
		case "start", "project-start", "placed-start":
			if err := validateLocalStart(req); err != nil {
				writeLine(conn, answer{E: err.Error()})
				return
			}
		default:
			writeLine(conn, answer{E: "not available in the terminal connection"})
			return
		}
	}
	if req.M == "memory-correct" {
		host, ok := c.(correctionHost)
		if !ok || req.Correction == nil || !host.ReceiveCorrection(ctx, caller, *req.Correction) {
			writeLine(conn, answer{E: "memory correction refused"})
			return
		}
		writeLine(conn, answer{R: json.RawMessage("true")})
		return
	}
	if req.M == "shared-index" {
		host, ok := c.(indexHost)
		if !ok {
			writeLine(conn, answer{E: "runner needs an update"})
			return
		}
		idx, err := host.SharedIndex(ctx, caller)
		if err != nil {
			writeLine(conn, answer{E: "shared memory unavailable"})
			return
		}
		data, _ := json.Marshal(idx)
		writeLine(conn, answer{R: data})
		return
	}
	if req.M == driveCapability {
		if h, ok := c.(DriveHost); ok {
			receiveSelection(ctx, conn, br, h, caller, req.Device)
		}
		return
	}
	if req.M == ModelCapability {
		if host, ok := c.(ModelHost); ok {
			receiveModel(ctx, conn, br, host, caller, req.Device)
		}
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, br); cancel() }() // the caller hung up
	speech := voice.Local
	if req.M == terminalVoice {
		svc, ok := c.(voice.Service)
		if !local || !ok {
			writeLine(conn, answer{E: "terminal voice unavailable"})
			return
		}
		speech = svc.Voice
	}
	if req.streamsPCM() {
		if req.Voice == nil || req.Voice.Op != "speak" || len(line) > 16384 {
			return
		}
		_ = conn.SetWriteDeadline(time.Now().Add(95 * time.Second))
		req.Voice.PCM = func(b []byte) error { return voice.WriteFrame(conn, b) }
		if _, err := speech(ctx, *req.Voice); err == nil && ctx.Err() == nil {
			_ = voice.WriteFrame(conn, nil)
		}
		return
	}
	if req.M == PlanCapability {
		host, ok := c.(PlanHost)
		if !ok || req.Plan == nil {
			return
		}
		ctx, stop := context.WithTimeout(ctx, 22*time.Second)
		defer stop()
		out, ok := host.ManagePlan(ctx, caller, *req.Plan)
		if !ok {
			writeLine(conn, answer{E: "runner authorization or plan check failed"})
			return
		}
		data, _ := json.Marshal(out)
		writeLine(conn, answer{R: data})
		return
	}
	// Never downgrade a Chat dispatch to an ordinary project start on old peers.
	if req.M == "chat-coder-start" || (req.New != nil && req.New.Dispatch != nil) {
		h, ok := c.(interface {
			AllowModel(context.Context, sol.Caller, string) bool
		})
		if req.M != "chat-coder-start" || !ok || req.New == nil || req.New.Dispatch == nil || !h.AllowModel(ctx, caller, req.New.ProjectDevice) {
			writeLine(conn, answer{E: "unverified Chat dispatch runner or caller"})
			return
		}
		req.M = "project-start"
	}
	if req.M == "project-folder" {
		h, ok := c.(interface {
			ReceiveFolder(context.Context, sol.Caller, runner.FolderRequest) (runner.FolderResult, error)
		})
		if !ok || req.Folder == nil {
			writeLine(conn, answer{E: "runner does not support new folders"})
			return
		}
		result, err := h.ReceiveFolder(ctx, caller, *req.Folder)
		if err != nil {
			writeLine(conn, answer{E: err.Error()})
			return
		}
		data, _ := json.Marshal(result)
		writeLine(conn, answer{R: data})
		return
	}
	if req.M == "daily-planning" {
		h, ok := c.(interface {
			ReceiveDaily(context.Context, sol.Caller, planning.Request) (planning.State, error)
		})
		if !ok || req.Daily == nil || req.Daily.Device == "" {
			writeLine(conn, answer{E: "planning unavailable"})
			return
		}
		out, e := h.ReceiveDaily(ctx, caller, *req.Daily)
		if e != nil {
			writeLine(conn, answer{E: "planning unavailable or changed"})
			return
		}
		data, _ := json.Marshal(out)
		writeLine(conn, answer{R: data})
		return
	}
	if req.M == "events" {
		ch, err := c.Events(ctx, req.ID, req.After)
		if err != nil {
			writeLine(conn, answer{E: err.Error()})
			return
		}
		for e := range ch {
			if writeLine(conn, e) != nil {
				return
			}
		}
		return
	}
	var res any
	if local && req.M == terminalVoice {
		res, err = speech(ctx, *req.Voice)
	} else if local && (req.M == "hello" || req.M == "start" || req.M == "project-start" || req.M == "placed-start") {
		res, err = serveLocal(ctx, c, req)
	} else {
		res, err = serve(ctx, c, req)
	}
	if err != nil {
		writeLine(conn, answer{E: err.Error()})
		return
	}
	b, _ := json.Marshal(res)
	writeLine(conn, answer{R: b})
}

func validateLocalStart(q request) error {
	n := q.New
	if n == nil || n.Origin != core.OriginClient || n.ProjectDevice != "" ||
		(q.M == "placed-start" && (n.Location == "" || n.Access == "" || (n.Mode == core.ModeChat) != (n.Project == ""))) ||
		(q.M == "start" && (n.Mode != core.ModeChat || n.Project != "")) ||
		(q.M == "project-start" && (n.Mode != core.ModeCoder || n.Project == "")) {
		return errors.New("choose ordinary Chat or a local Coder project")
	}
	return nil
}

func serveLocal(ctx context.Context, c core.Core, q request) (any, error) {
	info := helloOf(ctx, c)
	if h, ok := c.(interface{ LocalHello(context.Context) Info }); ok {
		info = h.LocalHello(ctx)
	}
	if q.M == "hello" {
		return info, nil
	}
	if !info.ModelConfigured {
		return nil, errors.New("set up a model on the selected runner before sending")
	}
	// The same app core used by the browser selects the runner, grants tools
	// and checks project paths. The terminal opens no independent core.
	return c.Start(ctx, *q.New)
}

func serve(ctx context.Context, c core.Core, q request) (any, error) {
	switch q.M {
	case "chat-model", "chat-effort", "chat-compress":
		ctrl, ok := c.(core.ChatController)
		if !ok {
			return nil, errors.New("update Raygent on the selected runner to use chat controls")
		}
		return ctrl.ChatControl(ctx, q.ID, strings.TrimPrefix(q.M, "chat-"), q.Text)
	case "voice":
		if q.Voice == nil || (q.Voice.Op != "status" && q.Voice.Op != "validate" && q.Voice.Op != "transcribe") {
			return nil, errors.New("missing voice request")
		}
		return voice.Local(ctx, *q.Voice)
	case "coding":
		srv, ok := c.(coding.Service)
		if !ok || q.Coding == nil || q.Coding.Host != "local" {
			return nil, errors.New("native sessions unavailable on this host")
		}
		return srv.Coding(ctx, *q.Coding)
	case "node":
		return c.Node(), nil
	case "grant_status":
		l, ok := c.(interface {
			GrantStatus(context.Context) []tools.GrantInfo
		})
		if !ok {
			return nil, errors.New("host does not advertise tools")
		}
		return l.GrantStatus(ctx), nil
	case "sol-view":
		v, ok := c.(SolViewer)
		if !ok {
			return nil, errNoSolView
		}
		return v.SolView(ctx)
	case "grant":
		g, ok := c.(core.Granter)
		if !ok {
			return nil, errors.New("the agent on that device can't change a conversation's tools yet (update Raygent there)")
		}
		return g.SetGrants(ctx, q.ID, q.Grants)
	case "access", "access-set", "chat-access", "project-access":
		if _, ok := c.(Helloer); ok && State(helloOf(ctx, c), nil) != StateReady {
			return nil, errors.New("select a local, ready runner first")
		}
		// Only the owner's own devices reach here (ServeConn checks Sol-Self and refuses
		// agents); the choice is stored on this runner and nothing a model reads can call this.
		ac, ok := c.(core.AccessController)
		if !ok {
			return nil, errNoAccess
		}
		if q.M == "project-access" && q.ID == "" {
			return nil, errNoAccess
		}
		if q.M == "chat-access" {
			q.ID = ""
		}
		if q.M != "access-set" {
			return ac.Access(ctx, q.ID)
		}
		if q.Change == nil || q.Change.Revision == "" {
			return nil, errors.New("check the runner before changing access")
		}
		return ac.SetAccess(ctx, q.ID, *q.Change)
	case "chat-access-set-v2", "project-access-set":
		// A client from before locations cannot show what it would be changing now.
		return nil, errors.New("update Raygent on the device you are using to change access here. Nothing was changed")
	case "hello":
		return helloOf(ctx, c), nil
	case "sessions":
		return c.Sessions(ctx)
	case "session":
		return c.Session(ctx, q.ID)
	case "start", "project-start", "project-start-access", "placed-start":
		if q.M == "placed-start" { // says where and how freely it runs, which an older runner refuses
			if q.New == nil || q.New.Dispatch != nil || q.New.Location == "" || q.New.Access == "" {
				return nil, errors.New("choose where the work runs and its access level")
			}
			if q.New.Project == "" {
				q.M = "start"
			}
		}
		if q.M == "project-start-access" && (q.New == nil || q.New.ProjectAccess == "") {
			return nil, errors.New("missing project access")
		}
		if q.M != "start" && (q.New == nil || q.New.Project == "" || q.New.ProjectDevice == "" || q.New.Mode != core.ModeCoder) {
			return nil, errors.New("select a project and runner")
		}
		if q.New == nil {
			return nil, errors.New("start needs a session")
		}
		q.New.Unplaced = q.New.Location == "" && q.New.Dispatch == nil
		// A newly paired client must not lose its draft to the local demo.
		if _, ok := c.(Helloer); ok {
			info := helloOf(ctx, c)
			if State(info, nil) != StateReady {
				return nil, errors.New("choose a compatible Raygent runner in Settings")
			}
			if !info.ModelConfigured {
				return nil, errors.New("set up a model on the selected runner before sending")
			}
		}
		return c.Start(ctx, *q.New)
	case "prompt-receipt":
		if q.RequestID == "" {
			return nil, errors.New("missing request ID")
		}
		return nil, c.Prompt(core.WithRequestID(ctx, q.RequestID), q.ID, q.Text)
	case "prompt":
		return nil, c.Prompt(ctx, q.ID, q.Text)
	case "cancel":
		return nil, c.Cancel(ctx, q.ID)
	case "confirm":
		return nil, c.Confirm(ctx, q.ID, q.ConfirmI, q.ConfirmA)
	case "wait":
		return c.Wait(ctx, q.ID)
	case "archive":
		ar, ok := c.(core.Archiver)
		if !ok {
			return nil, errNoArchive
		}
		return nil, ar.Archive(ctx, q.ID, q.Text == "archived")
	case "offer":
		o, ok := c.(core.OfferController)
		if !ok {
			return nil, core.ErrNoOffer
		}
		if q.Text == "accept" {
			return o.AcceptOffer(ctx, q.ID, q.RequestID)
		}
		return o.DeclineOffer(ctx, q.ID, q.RequestID)
	case "process-input", "tool-log", "resume":
		return control(ctx, c, q)
	case "rename":
		return nil, c.Rename(ctx, q.ID, q.Text)
	case "delete", "project-delete-v2":
		if _, ok := c.(Helloer); ok && !slices.Contains(helloOf(ctx, c).Caps, "coder") {
			return nil, errors.New("delete on the original runner")
		}
		if q.M == "project-delete-v2" {
			if q.Deletion == nil || q.Deletion.Epoch == "" {
				return nil, errors.New("refresh project history before deleting")
			}
			ctx = core.WithDeleteOptions(ctx, *q.Deletion)
		}
		return nil, c.Delete(ctx, q.ID)
	case "workspace", "workspace_diff":
		w, ok := c.(core.Workspaces)
		if !ok {
			return nil, errNoWorkspaces
		}
		if q.M == "workspace" {
			return w.Workspace(ctx, q.ID)
		}
		return w.WorkspaceDiff(ctx, q.ID, q.Text)
	case "processes", "process_log", "process_stop":
		p, ok := c.(core.ProcessKeeper)
		if !ok {
			return nil, errNoProcesses
		}
		if q.M == "processes" {
			return p.Processes(ctx, q.ID)
		}
		if q.Process == nil {
			return nil, core.ErrNoProcess
		}
		if q.M == "process_log" {
			return p.ProcessLog(ctx, q.ID, *q.Process)
		}
		return p.StopProcess(ctx, q.ID, q.Process.ID)
	case "art_list", "art_content", "art_create", "art_save", "art_restore", "art_duplicate":
		src, ok := c.(artifact.Source)
		if !ok || q.Art == nil {
			return nil, errNoArtifacts
		}
		return serveArtifact(ctx, src, q.M, *q.Art)
	}
	return nil, fmt.Errorf("unknown request %q", q.M)
}

func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// DialFunc opens a stream to the host's agent.
type DialFunc func(ctx context.Context) (net.Conn, error)

// Dialer is how a Client reaches a host: by Sol's Dial to the person's own device.
func Dialer(api sol.API, person, device string) DialFunc {
	return func(ctx context.Context) (net.Conn, error) {
		return api.Dial(ctx, sol.DialRequest{Person: person, App: "raygent", Device: device, Path: Path})
	}
}

// Client is a core.Core whose agent runs on another device.
type Client struct {
	dial DialFunc
	node string
}

var _ core.Core = (*Client)(nil)

// NewClient returns the agent on the host reached by dial; node names it until the host says.
func NewClient(dial DialFunc, node string) *Client { return &Client{dial: dial, node: node} }

func (c *Client) call(ctx context.Context, q request, out any) error {
	q.Zone = core.Zone(ctx)
	timeout := 30 * time.Second
	if q.M == "project-start" || q.M == "project-start-access" || q.M == "chat-coder-start" || q.M == "placed-start" {
		timeout = 6 * time.Minute
	}
	if q.M == "access-set" { // a move to Podman may build the container first
		timeout = 16 * time.Minute
	}
	if q.M == "voice" || q.M == terminalVoice {
		timeout = 60 * time.Second
	}
	if q.streamsPCM() {
		timeout = 95 * time.Second
	}
	// Wait observes a running task, which may outlast an ordinary RPC.
	// Bound its dial and request write, not the task itself. Only the caller
	// decides how long to wait, and closing this observer does not cancel work.
	if q.M != "wait" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	dialCtx, finishDial := context.WithTimeout(ctx, timeout)
	conn, err := c.dial(dialCtx)
	finishDial()
	if err != nil {
		return hostErr(c.node, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if q.M == "wait" {
		dl := time.Now().Add(timeout)
		if end, ok := ctx.Deadline(); ok && end.Before(dl) {
			dl = end
		}
		_ = conn.SetWriteDeadline(dl)
	}
	if err := writeLine(conn, q); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if q.M == "voice" || q.M == streamSpeech || q.M == terminalVoice {
			return &HostError{Kind: KindUnavailable, Node: c.node, Err: fmt.Errorf("voice connection interrupted: %w", err)}
		}
		return err
	}
	if q.M == "wait" {
		_ = conn.SetWriteDeadline(time.Time{})
	}
	var reader io.Reader = conn
	if q.streamsPCM() {
		var sinkErr error
		err := voice.ReadPCM(reader, func(p []byte) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sinkErr = q.Voice.PCM(p)
			return sinkErr
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sinkErr != nil {
			return sinkErr
		}
		if err != nil {
			return &HostError{Kind: KindUnavailable, Node: c.node, Err: fmt.Errorf("voice stream interrupted: %w", err)}
		}
		return nil
	}
	if q.M == "shared-index" || q.M == PlanCapability || q.M == "voice" || q.M == terminalVoice {
		reader = io.LimitReader(conn, 512<<10)
	}
	line, err := bufio.NewReader(reader).ReadBytes('\n')
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &HostError{Kind: KindUnavailable, Node: c.node, Err: fmt.Errorf("it did not answer: %w", err)}
	}
	var a answer
	if err := json.Unmarshal(line, &a); err != nil {
		return err
	}
	if a.E != "" {
		return errors.New(a.E)
	}
	if out != nil && len(a.R) > 0 {
		return json.Unmarshal(a.R, out)
	}
	return nil
}

func (c *Client) Node() string { return c.node }

var _ core.Workspaces = (*Client)(nil)

// Workspace reads a session's working folder on the host.
func (c *Client) Workspace(ctx context.Context, id core.SessionID) (st workspace.Status, err error) {
	err = oldHost(c.call(ctx, request{M: "workspace", ID: id}, &st))
	return st, err
}

// WorkspaceDiff reads one changed file's diff on the host.
func (c *Client) WorkspaceDiff(ctx context.Context, id core.SessionID, path string) (d workspace.FileDiff, err error) {
	err = oldHost(c.call(ctx, request{M: "workspace_diff", ID: id, Text: path}, &d))
	return d, err
}

var _ core.ProcessKeeper = (*Client)(nil)

// Processes lists a chat's lasting commands on the host.
func (c *Client) Processes(ctx context.Context, id core.SessionID) (ps []core.ProcessInfo, err error) {
	return ps, noProcesses(c.call(ctx, request{M: "processes", ID: id}, &ps))
}

// ProcessLog reads the output of one of them.
func (c *Client) ProcessLog(ctx context.Context, id core.SessionID, q core.ProcessQuery) (l core.ProcessLog, err error) {
	return l, noProcesses(c.call(ctx, request{M: "process_log", ID: id, Process: &q}, &l))
}

// StopProcess ends one of them.
func (c *Client) StopProcess(ctx context.Context, id core.SessionID, process string) (p core.ProcessInfo, err error) {
	return p, noProcesses(c.call(ctx, request{M: "process_stop", ID: id, Process: &core.ProcessQuery{ID: process}}, &p))
}

func noProcesses(err error) error {
	switch {
	case err == nil:
		return nil
	case strings.HasPrefix(err.Error(), "unknown request") || err.Error() == errNoProcesses.Error():
		return errNoProcesses
	case err.Error() == core.ErrNoProcess.Error():
		return core.ErrNoProcess
	}
	return err
}

func oldHost(err error) error {
	if err != nil && (strings.HasPrefix(err.Error(), "unknown request") || err.Error() == errNoWorkspaces.Error()) {
		return errNoWorkspaces
	}
	return err
}

// Start starts a session on the host. The host's core enforces the mode; a Chat request
// answered by a host that does not know modes (it would run a full-tool session) is stopped
// and deleted there at once, and fails here, so a phone never widens a Chat by dispatch.
func (c *Client) Start(ctx context.Context, s core.NewSession) (info core.SessionInfo, err error) {
	if (s.Location == "" || s.Access == "") && s.Dispatch == nil && s.ProjectAccess == "" && s.Origin == core.OriginClient {
		// Say what the runner's own choice is, so it is not taken for a client without one.
		if st, err := c.Access(ctx, ""); err == nil {
			s.Location, s.Access = cmp.Or(s.Location, st.Location), cmp.Or(s.Access, st.Mode)
		}
	}
	method := "start"
	if s.Project != "" {
		method = "project-start"
		if s.ProjectAccess != "" {
			method = "project-start-access"
		}
		if s.Dispatch != nil {
			method = "chat-coder-start"
		}
	}
	if s.Location != "" && s.Access != "" && s.Dispatch == nil {
		method = "placed-start"
	}
	if err = c.call(ctx, request{M: method, New: &s}, &info); err != nil {
		return info, oldAccessHost(err)
	}
	if s.Mode == core.ModeChat && info.Mode != core.ModeChat {
		_ = c.Cancel(ctx, info.ID)
		_ = c.Delete(ctx, info.ID)
		return core.SessionInfo{}, fmt.Errorf("the agent on %s does not support Chat sessions yet; update Raygent there", c.node)
	}
	contained := s.Location == core.InPodman && info.Location == "" // an older runner has nothing else
	if s.Location != "" && info.Location != s.Location && !contained || s.Access != "" && info.Access != s.Access {
		// An older runner ignores the choice. Working somewhere else is never the answer to that.
		_ = c.Cancel(ctx, info.ID)
		_ = c.Delete(ctx, info.ID)
		return core.SessionInfo{}, fmt.Errorf("the agent on %s cannot choose where work runs yet; update Raygent there. Nothing was kept", c.node)
	}
	return info, nil
}

// Ping asks the host for its node name, to tell whether it is reachable now.
func (c *Client) Ping(ctx context.Context) error {
	var node string
	return c.call(ctx, request{M: "node"}, &node)
}

func (c *Client) Prompt(ctx context.Context, id core.SessionID, text string) error {
	if key := core.RequestID(ctx); key != "" {
		return c.call(ctx, request{M: "prompt-receipt", ID: id, Text: text, RequestID: key}, nil)
	}
	return c.call(ctx, request{M: "prompt", ID: id, Text: text}, nil)
}

func (c *Client) Cancel(ctx context.Context, id core.SessionID) error {
	return c.call(ctx, request{M: "cancel", ID: id}, nil)
}

func (c *Client) Confirm(ctx context.Context, id core.SessionID, confirmID string, a core.Answer) error {
	return c.call(ctx, request{M: "confirm", ID: id, ConfirmI: confirmID, ConfirmA: a}, nil)
}

func (c *Client) Sessions(ctx context.Context) (list []core.SessionInfo, err error) {
	err = c.call(ctx, request{M: "sessions"}, &list)
	return
}

func (c *Client) Session(ctx context.Context, id core.SessionID) (info core.SessionInfo, err error) {
	err = c.call(ctx, request{M: "session", ID: id}, &info)
	return
}

func (c *Client) Wait(ctx context.Context, id core.SessionID) (answer string, err error) {
	err = c.call(ctx, request{M: "wait", ID: id}, &answer)
	return
}

func (c *Client) Rename(ctx context.Context, id core.SessionID, title string) error {
	return c.call(ctx, request{M: "rename", ID: id, Text: title}, nil)
}

var _ core.Granter = (*Client)(nil)

// SetGrants changes a conversation's tools on the host; the host applies it on the next turn
// of the same chat (at once for a revoke).
func (c *Client) SetGrants(ctx context.Context, id core.SessionID, grants []string) (info core.SessionInfo, err error) {
	if grants == nil {
		grants = []string{}
	}
	err = c.call(ctx, request{M: "grant", ID: id, Grants: grants}, &info)
	return info, err
}

// Archive puts a session on the host away or back.
func (c *Client) Archive(ctx context.Context, id core.SessionID, archived bool) error {
	text := ""
	if archived {
		text = "archived"
	}
	err := c.call(ctx, request{M: "archive", ID: id, Text: text}, nil)
	if err != nil && (strings.HasPrefix(err.Error(), "unknown request") || err.Error() == errNoArchive.Error()) {
		return errNoArchive
	}
	return err
}

var _ core.OfferController = (*Client)(nil)

// AcceptOffer takes a suggestion in a chat on the host.
func (c *Client) AcceptOffer(ctx context.Context, id core.SessionID, offer string) (out core.OfferInfo, err error) {
	err = c.call(ctx, request{M: "offer", ID: id, RequestID: offer, Text: "accept"}, &out)
	return out, err
}

// DeclineOffer turns one down.
func (c *Client) DeclineOffer(ctx context.Context, id core.SessionID, offer string) (out core.OfferInfo, err error) {
	err = c.call(ctx, request{M: "offer", ID: id, RequestID: offer, Text: "decline"}, &out)
	return out, err
}

func (c *Client) Delete(ctx context.Context, id core.SessionID) error {
	o := core.Deletion(ctx)
	if o.Epoch != "" || o.Cleanup {
		return c.call(ctx, request{M: "project-delete-v2", ID: id, Deletion: &o}, nil)
	}
	return c.call(ctx, request{M: "delete", ID: id}, nil)
}

// Events streams the session's events from the host until ctx ends.
func (c *Client) Events(ctx context.Context, id core.SessionID, after int64) (<-chan core.Event, error) {
	dialCtx, finishDial := context.WithTimeout(ctx, 30*time.Second)
	conn, err := c.dial(dialCtx)
	finishDial()
	if err != nil {
		return nil, hostErr(c.node, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if err := writeLine(conn, request{M: "events", ID: id, After: after}); err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})
	ch := make(chan core.Event, 64)
	go func() {
		defer close(ch)
		defer conn.Close()
		defer stop()
		sc := bufio.NewScanner(conn)
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			var e core.Event
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.Seq <= 0 || e.Session != id {
				return // reconnect from last good cursor, never silently skip a bad event
			}
			select {
			case ch <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// Unavailable is the agent of a device chosen under "Run tasks on" that this device cannot
// reach or set up. Every call fails with the reason; nothing ever runs on this device instead,
// because the owner chose where tasks run and a silent switch would run them with another
// device's files, shell and keys.
type Unavailable struct {
	Name  string // the chosen device
	Cause error
	// ClientOnly is a device that never runs an agent (the phone): the way out is choosing a
	// computer, not "This device". Say, when set, replaces the whole sentence.
	ClientOnly bool
	Say        string
}

var _ core.Core = Unavailable{}

func (u Unavailable) err() error {
	he := hostErr(u.Name, u.Cause).(*HostError)
	he.Say = u.Say
	return &unavailableErr{he, u.ClientOnly}
}

// unavailableErr adds where to change the device to a HostError.
type unavailableErr struct {
	*HostError
	clientOnly bool
}

func (e *unavailableErr) Error() string {
	if e.clientOnly {
		return strings.TrimRight(e.HostError.Error(), ".") + ". Your draft is kept; choose or start a computer under Run tasks on"
	}
	return e.HostError.Error() + ". Choose This device under Run tasks on to work here"
}
func (e *unavailableErr) Unwrap() error { return e.HostError }

func (u Unavailable) Node() string { return u.Name }

// Access says the chosen runner can't be reached; it never describes this device instead.
func (u Unavailable) Access(context.Context, core.SessionID) (core.AccessState, error) {
	return core.AccessState{}, u.err()
}
func (u Unavailable) SetAccess(context.Context, core.SessionID, core.AccessChange) (core.AccessState, error) {
	return core.AccessState{}, u.err()
}

func (u Unavailable) Start(context.Context, core.NewSession) (core.SessionInfo, error) {
	return core.SessionInfo{}, u.err()
}
func (u Unavailable) Prompt(context.Context, core.SessionID, string) error { return u.err() }
func (u Unavailable) Cancel(context.Context, core.SessionID) error         { return u.err() }
func (u Unavailable) Confirm(context.Context, core.SessionID, string, core.Answer) error {
	return u.err()
}
func (u Unavailable) Sessions(context.Context) ([]core.SessionInfo, error) { return nil, u.err() }
func (u Unavailable) Session(context.Context, core.SessionID) (core.SessionInfo, error) {
	return core.SessionInfo{}, u.err()
}
func (u Unavailable) Events(context.Context, core.SessionID, int64) (<-chan core.Event, error) {
	return nil, u.err()
}
func (u Unavailable) Wait(context.Context, core.SessionID) (string, error) { return "", u.err() }
func (u Unavailable) Rename(context.Context, core.SessionID, string) error { return u.err() }
func (u Unavailable) Delete(context.Context, core.SessionID) error         { return u.err() }
func (u Unavailable) Archive(context.Context, core.SessionID, bool) error  { return u.err() }

func (u Unavailable) Workspace(context.Context, core.SessionID) (workspace.Status, error) {
	return workspace.Status{}, u.err()
}
func (u Unavailable) WorkspaceDiff(context.Context, core.SessionID, string) (workspace.FileDiff, error) {
	return workspace.FileDiff{}, u.err()
}

func (u Unavailable) Processes(context.Context, core.SessionID) ([]core.ProcessInfo, error) {
	return nil, u.err()
}
func (u Unavailable) ProcessLog(context.Context, core.SessionID, core.ProcessQuery) (core.ProcessLog, error) {
	return core.ProcessLog{}, u.err()
}
func (u Unavailable) StopProcess(context.Context, core.SessionID, string) (core.ProcessInfo, error) {
	return core.ProcessInfo{}, u.err()
}

// Coding contacts only the explicitly addressed host.
func (c *Client) Coding(ctx context.Context, q coding.Request) (coding.View, error) {
	q.Host = "local"
	var v coding.View
	err := c.call(ctx, request{M: "coding", Coding: &q}, &v)
	return v, err
}

// GrantStatus reports only the selected host's tools. A disconnected host
// cannot advertise a grant based on what happens to be installed on the phone.
func (c *Client) Access(ctx context.Context, id core.SessionID) (out core.AccessState, err error) {
	return out, oldAccessHost(c.call(ctx, request{M: "access", ID: id}, &out))
}

// SetAccess changes a location or level on the runner that keeps it.
func (c *Client) SetAccess(ctx context.Context, id core.SessionID, set core.AccessChange) (out core.AccessState, err error) {
	if set.Revision == "" {
		before, e := c.Access(ctx, id)
		if e != nil {
			return out, e
		}
		set.Revision = before.Revision
	}
	return out, oldAccessHost(c.call(ctx, request{M: "access-set", ID: id, Change: &set}, &out))
}

func oldAccessHost(err error) error {
	if err != nil && strings.HasPrefix(err.Error(), "unknown request") {
		return errNoAccess
	}
	return err
}

func (c *Client) GrantStatus(ctx context.Context) []tools.GrantInfo {
	var out []tools.GrantInfo
	if err := c.call(ctx, request{M: "grant_status"}, &out); err != nil {
		return nil
	}
	return out
}

// TerminalVoice is for the same-user app socket only.
func (c *Client) TerminalVoice(ctx context.Context, q voice.Request) (voice.Result, error) {
	var out voice.Result
	if !validTerminalVoice(&q, q.Binding) || (q.Op == "speak" && q.PCM == nil) {
		return out, errors.New("invalid terminal voice request")
	}
	err := c.call(ctx, request{M: terminalVoice, Voice: &q, VoiceBinding: q.Binding}, &out)
	if err == nil && q.Op != "speak" && out.Error == "" &&
		(!out.Ready || out.Playback != voice.Playback || out.Binding == "" || !out.Selection.Known()) {
		return out, errors.New("update Raygent on the selected runner to use Phonon")
	}
	return out, err
}

func (c *Client) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	var out voice.Result
	method := "voice"
	if q.Op == "speak" {
		if !voice.ValidText(q.Text) || q.PCM == nil {
			return out, errors.New("invalid speech request")
		}
		method = streamSpeech
	}
	err := c.call(ctx, request{M: method, Voice: &q}, &out)
	if q.Op == "status" && out.Ready && (out.Playback != voice.Playback || len(out.Packs) == 0) {
		return voice.Result{Error: "Update Raygent on the selected runner to use Phonon."}, nil
	}
	return out, err
}

func (c *Client) ChatControl(ctx context.Context, id core.SessionID, op, name string) (out core.ChatResult, err error) {
	if op != "model" && op != "effort" && op != "compress" {
		return out, errors.New("unknown chat command")
	}
	err = c.call(ctx, request{M: "chat-" + op, ID: id, Text: name}, &out)
	return
}

func (c *Client) ProjectFolder(ctx context.Context, q runner.FolderRequest) (out runner.FolderResult, err error) {
	err = c.call(ctx, request{M: "project-folder", Folder: &q}, &out)
	return
}

func (c *Client) Daily(ctx context.Context, q planning.Request) (out planning.State, err error) {
	err = c.call(ctx, request{M: "daily-planning", Daily: &q}, &out)
	return
}
