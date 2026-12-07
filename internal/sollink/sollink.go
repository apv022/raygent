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
	"os"
	"os/exec"
	"path/filepath"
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

	mu      sync.Mutex
	catalog []sol.ActionSpec
	fetched time.Time
}

// FromAPI wraps the app API Raygent was started with.
func FromAPI(api sol.API, self string) *Link { return &Link{api: api, Self: self} }

// API is the underlying app API.
func (l *Link) API() sol.API { return l.api }

// terminalManifest is what Raygent registers as when it runs outside Sol.
const terminalManifest = `{"id": "raygent-terminal", "name": "Raygent (terminal)", "version": "0.1.0",
 "description": "Raygent running in a terminal: uses your Sol apps' actions and posts to your inbox.",
 "icon": "agent", "scopes": ["actions", "inbox", "people"], "runs_on": ["any"], "actions": []}`

type saved struct {
	API   string `json:"api"`
	Token string `json:"token"`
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
				_, werr := c.WhoAmI(cctx)
				cancel()
				if werr == nil {
					return &Link{api: c, Self: "raygent-terminal"}, nil
				}
				if !errors.Is(werr, sol.ErrUnauthorized) {
					return nil, fmt.Errorf("sol: %w", werr) // not running, most likely
				}
			}
		}
	}
	solBin := os.Getenv("RAYGENT_SOL")
	if solBin == "" {
		solBin = "sol"
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, solBin, "app", "connect")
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
	if l.catalog != nil && time.Since(l.fetched) < 5*time.Minute {
		return l.catalog, nil
	}
	all, err := l.api.Actions(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []sol.ActionSpec
	for _, a := range all {
		app, _, _ := strings.Cut(a.Name, ".")
		if app == l.Self || app == "raygent" || app == "raygent-terminal" {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	l.catalog, l.fetched = out, time.Now()
	return out, nil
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
		app, _, _ := strings.Cut(a.Name, ".")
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
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Effect      string          `json:"effect"`
	Approval    string          `json:"approval,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"`
}

// Search returns the actions whose name or description contains every word of query (all of
// one app when query is just its name), at most limit.
func (l *Link) Search(ctx context.Context, query string, limit int) ([]ActionInfo, error) {
	cat, err := l.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(query))
	var out []ActionInfo
	for _, a := range cat {
		hay := strings.ToLower(a.Name + " " + a.Description)
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(hay, w)
		}
		if !ok {
			continue
		}
		in, _ := json.Marshal(a.Input)
		out = append(out, ActionInfo{Name: a.Name, Description: a.Description, Effect: a.Effect, Approval: a.Approval, Input: in})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// ErrDenied is returned when the person denied an approval.
var ErrDenied = errors.New("the owner denied this in the Sol inbox")

// Call runs an action. When Sol asks the person to approve it, Call waits (up to wait) for
// the answer in the inbox and returns the approved action's output.
func (l *Link) Call(ctx context.Context, action string, args json.RawMessage, person string, wait time.Duration) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := l.api.CallAction(ctx, sol.ActionCall{Action: action, Args: args, Person: person})
	if err != nil {
		return nil, err
	}
	if res.Approval == "" {
		return res.Output, nil
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		items, err := l.api.Inbox(ctx)
		if err != nil {
			continue
		}
		for _, it := range items {
			if it.ID != res.Approval {
				continue
			}
			switch it.Answer {
			case "":
				// still open
			case "approved":
				if it.Error != nil {
					return nil, it.Error
				}
				if it.Outcome != "" {
					return it.Result, nil
				}
			case "denied":
				return nil, ErrDenied
			default:
				return nil, fmt.Errorf("the approval %s", it.Answer)
			}
		}
	}
	return nil, fmt.Errorf("still waiting for the owner's approval in the Sol inbox (%s); try again later", res.Approval)
}

// Notify posts a notice to the person's Sol inbox, which their devices show.
func (l *Link) Notify(ctx context.Context, title, body string) error {
	_, err := l.api.PostInbox(ctx, sol.InboxPost{Kind: "notice", Title: title, Body: body})
	return err
}

// Devices lists the person's devices.
func (l *Link) Devices(ctx context.Context) ([]sol.Device, error) { return l.api.Devices(ctx) }
