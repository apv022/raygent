package sollink

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A Sol agent key is an identity the owner makes for Raygent, limited to the apps they pick,
// revocable at any time and written down in Sol's activity log. With one, routine changes
// inside its scopes run without a Sol Inbox approval each; without one, Raygent keeps using
// its app token and Sol asks per change. Raygent only ever uses a key it finds. It never makes,
// renews or widens one. The key file is read by the sol command, never by a tool or a model.

// AgentKeyName is the agent name the owner gives the key.
const AgentKeyName = "raygent"

// KeyInfo describes the agent key, without the key.
type KeyInfo struct {
	// State is "none", "ready", "expired", "revoked" or "unusable".
	State   string    `json:"state"`
	Reason  string    `json:"reason,omitempty"`
	Scopes  []string  `json:"scopes,omitempty"`
	Expires time.Time `json:"expires,omitzero"`

	file string
}

// Ready reports whether the key can be used now.
func (k KeyInfo) Ready() bool { return k.State == "ready" }

// Allows reports whether the key's scopes cover action for person ("" and me are the owner).
// It mirrors Sol's own check, which stays the one that counts.
func (k KeyInfo) Allows(action, person, me string) bool {
	if !k.Ready() {
		return false
	}
	if person == "" {
		person = me
	}
	app, ok, anyPerson := AppOf(action), false, true
	var people []string
	for _, s := range k.Scopes {
		if p, is := strings.CutPrefix(s, "person:"); is {
			anyPerson = false
			people = append(people, p)
			continue
		}
		ok = ok || s == "*" || s == app+".*" || s == action
	}
	return ok && (anyPerson || person != "" && slices.Contains(people, person))
}

// agentKeyFile is where the owner's key for Raygent is: RAYGENT_SOL_AGENT_KEY, else where
// `sol agent new raygent` writes it.
func agentKeyFile() string {
	if f := os.Getenv("RAYGENT_SOL_AGENT_KEY"); f != "" {
		if f == "off" {
			return ""
		}
		return f
	}
	dir := StateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "agents", AgentKeyName+".key")
}

// StateDir is where Sol keeps its keys and state on this device, "" when there is no home.
func StateDir() string {
	if dir := os.Getenv("SOL_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Sol")
	}
	return filepath.Join(home, ".local", "share", "sol")
}

// findAgentKey looks for the owner's key and asks Sol what it may do.
func findAgentKey(ctx context.Context) KeyInfo {
	f := agentKeyFile()
	st, err := os.Stat(f)
	if f == "" || err != nil {
		return KeyInfo{State: "none", Reason: "the owner has not made an agent key for Raygent on this device"}
	}
	if st.Mode().Perm()&0o077 != 0 {
		return KeyInfo{State: "unusable", Reason: "the agent key file can be read by other users of this computer; make it private (chmod 600)"}
	}
	if !HasSolCommand() {
		return KeyInfo{State: "unusable", Reason: "there is an agent key but no sol command here to use it"}
	}
	b, err := os.ReadFile(f)
	var key struct {
		Name string `json:"name"`
	}
	if err != nil || json.Unmarshal(b, &key) != nil || key.Name == "" {
		return KeyInfo{State: "unusable", Reason: "the agent key file cannot be read"}
	}
	out, err := exec.CommandContext(ctx, solBin(), "agent", "list", "--json").Output()
	if err != nil {
		return KeyInfo{State: "unusable", Reason: "Sol did not say what the agent key may do"}
	}
	var rows []struct {
		Name    string    `json:"name"`
		Scopes  []string  `json:"scopes"`
		Expires time.Time `json:"expires"`
		Revoked bool      `json:"revoked"`
		Cert    []byte    `json:"cert"` // only on the device that issued it
	}
	if json.Unmarshal(out, &rows) != nil {
		return KeyInfo{State: "unusable", Reason: "Sol gave an unexpected answer about agent keys"}
	}
	for _, r := range rows {
		if r.Name != key.Name || len(r.Cert) == 0 {
			continue
		}
		k := KeyInfo{State: "ready", Scopes: r.Scopes, Expires: r.Expires, file: f}
		switch {
		case r.Revoked:
			k.State, k.Reason = "revoked", "the owner revoked the agent key"
		case time.Now().After(r.Expires):
			k.State, k.Reason = "expired", "the agent key expired; the owner can renew it with: sol agent renew "+key.Name
		}
		return k
	}
	return KeyInfo{State: "unusable", Reason: "this device did not issue the agent key in that file"}
}

// KeyHelp is the text beside AgentKeyCommand in Settings.
const KeyHelp = "Without an agent key, Sol asks you in its Inbox about every change Raygent makes in an app. " +
	"With one, everyday changes in the apps you name run at once, within the access level you chose here. " +
	"Deleting, and anything an app itself guards, still asks you in Sol; sharing, sending and paying ask you in Raygent first. " +
	"Passwords and Sol's own settings are never included. " +
	"Run the command yourself in a terminal on the runner, leave out any app you like, and take it back at any time with: sol agent revoke raygent"

// AgentKeyCommand is what the owner types to let Raygent make routine changes in apps
// (vaults, Sol itself and Raygent are left out).
func AgentKeyCommand(apps []string) string {
	var b strings.Builder
	b.WriteString("sol agent new " + AgentKeyName)
	n := 0
	for _, a := range apps {
		if !ownWay(a) {
			b.WriteString(" --scope '" + a + ".*'")
			n++
		}
	}
	if n == 0 {
		return ""
	}
	b.WriteString(" --person self --days 90")
	return b.String()
}

var errKeyRefused = errors.New("Sol refused the agent key")
