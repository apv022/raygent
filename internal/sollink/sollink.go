// Package sollink is Raygent's connection to Sol as an app: the action catalog of every app
// on this person's Sol (so the model can use them as typed tools), calling those actions
// (waiting for the person's approval in the Sol inbox when an action asks for one), notices
// in the inbox, and the person's devices.
//
// Started by Sol, Raygent already holds an app token (sol.FromEnv). Started in a terminal, it
// registers once as the external app "raygent-terminal" (`sol app connect`, the request on
// stdin) and keeps that token in its node-local config directory, mode 600.
package sollink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// Link is a live connection to Sol.
type Link struct {
	api sol.API
	// Self is the app id Raygent appears as (its own actions are left out of the catalog).
	Self string

	// Direct lets routine edits of the owner's own things run through the sol command, as the
	// person on their own device, instead of as an app that Sol asks about. Auto mode turns it
	// on where there is a sol command. It never covers deleting, sharing, sending, paying,
	// secrets, Sol's own settings or an action that declares its own approval (see Route).
	Direct bool

	mu      sync.Mutex
	catalog []sol.ActionSpec
	fetched time.Time

	inbox inbox
	env   envCache
}

// FromAPI wraps the app API Raygent was started with.
func FromAPI(api sol.API, self string) *Link { return &Link{api: api, Self: self} }

// API is the underlying app API.
func (l *Link) API() sol.API { return l.api }

// terminalManifest is what Raygent registers as when it runs outside Sol.
const terminalManifest = `{"id": "raygent-terminal", "name": "Raygent (terminal)", "version": "0.1.0",
 "description": "Raygent running in a terminal: uses your Sol apps' actions and posts to your inbox.",
 "icon": "agent", "scopes": ["actions", "inbox", "people", "dial"], "runs_on": ["any"], "actions": []}`

type saved struct {
	API   string `json:"api"`
	Token string `json:"token"`
}

// terminalScopes are the scopes terminalManifest asks for.
func terminalScopes() []string {
	var m struct{ Scopes []string }
	_ = json.Unmarshal([]byte(terminalManifest), &m)
	return m.Scopes
}

// hasScopes reports whether granted holds every scope in want.
func hasScopes(granted, want []string) bool {
	for _, w := range want {
		if !slices.Contains(granted, w) {
			return false
		}
	}
	return true
}

// Connect returns a Link for a program Sol did not start: the saved registration in
// configDir/sol-link.json if it still works, else a new one through `sol app connect`.
func Connect(ctx context.Context, configDir string) (*Link, error) {
	f := filepath.Join(configDir, "sol-link.json")
	if b, err := os.ReadFile(f); err == nil {
		var s saved
		if json.Unmarshal(b, &s) == nil && s.Token != "" {
			if c, err := sol.New(s.API, s.Token); err == nil {
				cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				me, werr := c.WhoAmI(cctx)
				cancel()
				// A registration from an older Raygent (before "dial") is made again, so the
				// scopes Raygent needs now are granted.
				if werr == nil && hasScopes(me.App.Scopes, terminalScopes()) {
					return &Link{api: c, Self: "raygent-terminal"}, nil
				}
				if werr != nil && !errors.Is(werr, sol.ErrUnauthorized) {
					return nil, fmt.Errorf("sol: %w", werr) // not running, most likely
				}
			}
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, solBin(), "app", "connect")
	cmd.Stdin = strings.NewReader(`{"manifest": ` + terminalManifest + `}`)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("connecting to Sol: %s", msg)
	}
	var got struct {
		ID, Token, API string
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Token == "" {
		return nil, errors.New("connecting to Sol: unexpected answer from sol app connect")
	}
	c, err := sol.New(got.API, got.Token)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(configDir, 0o700); err == nil {
		b, _ := json.Marshal(saved{API: got.API, Token: got.Token})
		_ = os.WriteFile(f, b, 0o600)
	}
	return &Link{api: c, Self: got.ID}, nil
}

// Catalog returns every action of every app but Raygent's own, refreshed every few minutes.
func (l *Link) Catalog(ctx context.Context) ([]sol.ActionSpec, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.catalog != nil && time.Since(l.fetched) < catalogTTL {
		return l.catalog, nil
	}
	all, err := l.api.Actions(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []sol.ActionSpec
	own := false
	for _, a := range all {
		app, _, _ := strings.Cut(a.Name, ".")
		own = own || app == "sol"
		if app == l.Self || app == "raygent" || app == "raygent-terminal" {
			continue
		}
		out = append(out, a)
	}
	if !own && len(out) > 0 {
		// Sol answers its own actions on this door but does not list them.
		out = append(out, solReads()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	l.catalog, l.fetched = out, time.Now()
	return out, nil
}

const catalogTTL = 5 * time.Minute

// Refresh forgets what was read about apps, so the next look sees one installed, updated or
// started a moment ago.
func (l *Link) Refresh() {
	l.mu.Lock()
	l.fetched = time.Time{}
	l.mu.Unlock()
	l.env.drop()
}

// Spec returns one action's declaration, looking again once when it is not known yet.
func (l *Link) Spec(ctx context.Context, action string) (sol.ActionSpec, bool, error) {
	for try := 0; ; try++ {
		cat, err := l.Catalog(ctx)
		if err != nil {
			return sol.ActionSpec{}, false, err
		}
		for _, a := range cat {
			if a.Name == action {
				return a, true, nil
			}
		}
		l.mu.Lock()
		fresh := time.Since(l.fetched) < 10*time.Second
		l.mu.Unlock()
		if try > 0 || fresh {
			return sol.ActionSpec{}, false, nil
		}
		l.Refresh()
	}
}

// Index is a short summary for the prompt: each app and how many actions it has.
func (l *Link) Index(ctx context.Context) string {
	cat, err := l.Catalog(ctx)
	if err != nil || len(cat) == 0 {
		return ""
	}
	count := map[string]int{}
	var apps []string
	for _, a := range cat {
		app := AppOf(a.Name)
		if app == "sol" {
			continue
		}
		if count[app] == 0 {
			apps = append(apps, app)
		}
		count[app]++
	}
	var b strings.Builder
	for _, a := range apps {
		fmt.Fprintf(&b, "%s (%d), ", a, count[a])
	}
	return strings.TrimSuffix(b.String(), ", ")
}

// ActionInfo is one action as the model sees it.
type ActionInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Effect      string `json:"effect"`
	Approval    string `json:"approval,omitempty"`
	// OutputSecret marks an action whose answer is a secret. It is never shown to a model.
	OutputSecret bool            `json:"output_secret,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
}

// ErrDenied is returned when the person denied an approval.
var ErrDenied = errors.New("the owner denied this in the Sol inbox")

// Route is how a call reaches Sol, and so who asks the owner.
type Route string

const (
	RouteRead   Route = "read"   // runs at once with the app token
	RouteKey    Route = "key"    // runs at once with the owner's agent key
	RouteOwner  Route = "owner"  // runs at once as the owner (Auto mode, routine edits only)
	RouteInbox  Route = "inbox"  // Sol asks the owner in its Inbox, for each call
	RoutePerson Route = "person" // runs in another person's Sol, under their rules
)

// Route says how a call of a for person would run. confirmed: the owner approved exactly this
// call in Raygent, which is what lets a scoped key share, send or delete.
func (l *Link) Route(ctx context.Context, a sol.ActionSpec, person string, confirmed bool) Route {
	c := Classify(a)
	if person != "" {
		return RoutePerson
	}
	if c.Read && !c.Guarded && !c.Secret {
		return RouteRead
	}
	if c.Read || c.Guarded || c.Secret || a.SecretArgs() || ownWay(AppOf(a.Name)) {
		return RouteInbox
	}
	reaches := c.External || c.Destructive || c.Money
	if (confirmed || !reaches) && l.agentKey(ctx).Allows(a.Name, person, l.me(ctx)) {
		return RouteKey
	}
	if l.Direct && !reaches && slices.Contains(routineVerbs, verbWords(a.Name)[0]) {
		return RouteOwner
	}
	return RouteInbox
}

// CallOptions say how to run a call.
type CallOptions struct {
	// Person is a contact's id, to call their app instead of the owner's.
	Person string
	// Confirmed: the owner approved exactly this call in Raygent.
	Confirmed bool
	// DryRun asks the app what it would do.
	DryRun bool
	// Wait is how long to wait for an approval in the Sol Inbox.
	Wait time.Duration
	// Filed is told the approval's id as soon as Sol asks, before the wait.
	Filed func(id string)
}

// Call runs an action. When Sol asks the person to approve it, Call waits (up to wait) for
// the answer in the inbox and returns the approved action's output.
func (l *Link) Call(ctx context.Context, action string, args json.RawMessage, person string, wait time.Duration) (json.RawMessage, error) {
	return l.CallWith(ctx, action, args, CallOptions{Person: person, Wait: wait})
}

// CallWith is Call with options.
func (l *Link) CallWith(ctx context.Context, action string, args json.RawMessage, o CallOptions) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !o.DryRun && o.Person == "" {
		// An action the catalog does not know goes the asking way, never a shortcut.
		if a, ok, err := l.Spec(ctx, action); err == nil && ok {
			switch l.Route(ctx, a, "", o.Confirmed) {
			case RouteOwner:
				return solDo(ctx, action, args, "")
			case RouteKey:
				out, err := solDoAs(ctx, l.agentKey(ctx).file, action, args)
				if !errors.Is(err, errKeyRefused) {
					return out, err
				}
				// Expired or revoked since it was checked. Sol ran nothing, so ask instead.
				l.env.drop()
			}
		}
	}
	res, err := l.api.CallAction(ctx, sol.ActionCall{Action: action, Args: args, Person: o.Person, DryRun: o.DryRun})
	if err != nil {
		if appGone(err) {
			l.Refresh() // removed, updated or stopped since the catalog was read
		}
		return nil, err
	}
	if res.Approval == "" {
		return res.Output, nil
	}
	if o.Filed != nil {
		o.Filed(res.Approval)
	}
	return l.await(ctx, res.Approval, o.Wait)
}

// TaskNotice sends only fixed copy. A receipt acknowledges the inbox, never the screen.
func (l *Link) TaskNotice(ctx context.Context, device, kind, chat, event string) error {
	title := map[string]string{"scheduled": "Raygent scheduled update ready", "confirm": "Raygent needs approval", "done": "Raygent finished", "failed": "Raygent task failed", "paused": "Raygent paused its work"}[kind]
	if title == "" {
		return sol.ErrBadRequest
	}
	if device == "" {
		return l.Notify(ctx, title, "")
	}
	p := sol.InboxPost{To: "self", Device: device, Kind: "notice", Title: title, Thread: chat, Event: event}
	r, err := l.api.PostInbox(ctx, p)
	if err != nil {
		return err
	}
	if r.ID == "" || r.Device != device {
		return sol.ErrUnavailable
	}
	return nil
}

// Notify posts a notice to the person's Sol inbox, which their devices show.
func (l *Link) Notify(ctx context.Context, title, body string) error {
	_, err := l.api.PostInbox(ctx, sol.InboxPost{Kind: "notice", Title: title, Body: body})
	return err
}

// Devices lists the person's devices.
func (l *Link) Devices(ctx context.Context) ([]sol.Device, error) { return l.api.Devices(ctx) }

// fileInfo is a row of files.list.
type fileInfo struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // file or dir
	Size int64  `json:"size"`
	Blob string `json:"blob"`
	Copy bool   `json:"copy"` // a conflict copy
}

// maxPull bounds one file of a pulled folder: the brain is small text.
const maxPull = 4 << 20

// PullFolder mirrors the SolDrive folder remote into the local directory, through the Files
// app's actions (a device that cannot see SolDrive on disk, such as a phone). Only changed files
// are fetched; files gone from SolDrive are removed here. It returns how many files changed.
func (l *Link) PullFolder(ctx context.Context, remote, local string) (int, error) {
	indexFile := filepath.Join(local, ".sol-pull.json")
	old := map[string]string{}
	if b, err := os.ReadFile(indexFile); err == nil {
		_ = json.Unmarshal(b, &old)
	}
	now := map[string]string{}
	changed := 0
	var walk func(dir string) error
	walk = func(dir string) error {
		out, err := l.Call(ctx, "files.list", mustJSON(map[string]string{"path": dir}), "", 0)
		if err != nil {
			return err
		}
		var rows []fileInfo
		if err := json.Unmarshal(unwrap(out), &rows); err != nil {
			return fmt.Errorf("files.list %s: %w", dir, err)
		}
		for _, r := range rows {
			rel := strings.TrimPrefix(strings.TrimPrefix(r.Path, remote), "/")
			// Chats/ is the shared chat library: read through its own reader, not part of the brain.
			if rel == "" || strings.Contains(rel, "..") || r.Copy || rel == "Chats" || strings.HasPrefix(rel, "Chats/") {
				continue
			}
			switch {
			case r.Type == "dir":
				if err := walk(r.Path); err != nil {
					return err
				}
			case r.Blob != "" && r.Size <= maxPull:
				now[rel] = r.Blob
				if old[rel] == r.Blob {
					continue
				}
				if err := l.fetch(ctx, r.Blob, filepath.Join(local, filepath.FromSlash(rel))); err != nil {
					return fmt.Errorf("%s: %w", r.Path, err)
				}
				changed++
			}
		}
		return nil
	}
	if err := walk(remote); err != nil {
		return changed, err
	}
	for rel := range old {
		if _, ok := now[rel]; !ok {
			if os.Remove(filepath.Join(local, filepath.FromSlash(rel))) == nil {
				changed++
			}
		}
	}
	b, _ := json.Marshal(now)
	_ = os.WriteFile(indexFile, b, 0o600)
	return changed, nil
}

func (l *Link) fetch(ctx context.Context, blob, dst string) error {
	rc, err := l.api.GetBlob(ctx, blob, sol.BlobOptions{})
	if err != nil {
		return err
	}
	defer rc.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(rc, maxPull+1)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// unwrap takes a result out of an envelope, if the answer has one.
func unwrap(raw json.RawMessage) json.RawMessage {
	var env map[string]json.RawMessage
	if json.Unmarshal(raw, &env) == nil {
		for _, k := range []string{"result", "output", "entries", "items", "files", "results"} {
			if v, ok := env[k]; ok {
				return v
			}
		}
	}
	return raw
}

// HasSolCommand reports whether the sol command is installed here.
func HasSolCommand() bool {
	_, err := exec.LookPath(solBin())
	return err == nil
}

func solBin() string {
	if b := os.Getenv("RAYGENT_SOL"); b != "" {
		return b
	}
	return "sol"
}

// solDo runs `sol do <action> --json --args -` (arguments on stdin, never argv) as the person.
func solDo(ctx context.Context, action string, args json.RawMessage, person string) (json.RawMessage, error) {
	return runSolDo(ctx, action, args, person, nil)
}

// solDoAs is solDo as the agent whose key is in keyFile.
func solDoAs(ctx context.Context, keyFile, action string, args json.RawMessage) (json.RawMessage, error) {
	out, err := runSolDo(ctx, action, args, "", append(os.Environ(), "SOL_AGENT_KEY="+keyFile))
	if err != nil && (strings.Contains(err.Error(), "agent") && (errors.Is(err, sol.ErrUnauthorized) || errors.Is(err, sol.ErrForbidden)) ||
		strings.HasPrefix(err.Error(), "sol do: no action ")) {
		return nil, errKeyRefused
	}
	return out, err
}

// appGone reports an answer that means the catalog is out of date, not that a file or a task
// is missing.
func appGone(err error) bool {
	var se *sol.Error
	if !errors.As(err, &se) {
		return false
	}
	return se.Code == "not_found" && (strings.HasPrefix(se.Message, "no such action") || strings.HasPrefix(se.Message, "no app ")) ||
		se.Code == "unavailable" || se.Code == "not_implemented"
}

func runSolDo(ctx context.Context, action string, args json.RawMessage, person string, env []string) (json.RawMessage, error) {
	argv := []string{"do", action, "--json", "--args", "-"}
	if person != "" {
		argv = append(argv, "--person", person)
	}
	cmd := exec.CommandContext(ctx, solBin(), argv...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(args)
	cmd.WaitDelay = 2 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err == nil {
		return json.RawMessage(bytes.TrimSpace(out.Bytes())), nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 3 {
		return nil, fmt.Errorf("waiting for approval in the Sol inbox: %s", strings.TrimSpace(out.String()+errb.String()))
	}
	msg := strings.TrimSpace(errb.String())
	if msg == "" {
		msg = err.Error()
	}
	// Preserve typed CLI errors at the boundary, just like CallAction.
	if rest, ok := strings.CutPrefix(msg, "sol do: sol: "); ok {
		if code, text, ok := strings.Cut(rest, ": "); ok && solCode(code) {
			return nil, sol.Errorf(code, text)
		}
	}
	if ee != nil && ee.ExitCode() == 2 && !strings.HasPrefix(msg, "sol do: no action ") {
		return nil, sol.Errorf("bad_request", strings.TrimPrefix(msg, "sol do: ")) // refused before it was sent
	}
	return nil, errors.New(msg)
}

func solCode(c string) bool {
	switch c {
	case "bad_request", "unauthorized", "forbidden", "not_found", "conflict", "unavailable", "not_implemented", "internal":
		return true
	}
	return false
}
