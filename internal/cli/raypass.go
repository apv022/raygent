package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/sollink"
)

// Keys can live in Raypass, Sol's end-to-end encrypted password manager, so they sync to every
// device without ever being written in the clear: config.toml says key = "raypass:<item name>"
// and Raygent asks Raypass for that login's password through `sol do`. The key is kept in
// memory only, for the life of the process.

// RaypassPrefix marks a key held in Raypass.
const RaypassPrefix = "raypass:"

// SolCryptPrefix is written for all new encrypted key references.
const SolCryptPrefix = "solcrypt:"

// VaultReference accepts both persistent formats without changing stored settings.
func VaultReference(key string) bool {
	return strings.HasPrefix(key, SolCryptPrefix) || strings.HasPrefix(key, RaypassPrefix)
}

var vaultActions = cliVaultActions

// Read only the advertised action names. An error is never evidence of absence.
func cliVaultActions(ctx context.Context, app string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, solBin(), "do", "--help", app)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		if strings.HasPrefix(stderr.String(), fmt.Sprintf("sol do: no app %q with actions (", app)) {
			return nil, nil
		}
		return nil, errors.New("could not discover vault actions; check Sol")
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) > 1 && strings.HasPrefix(f[0], app+".") {
			out[f[0]] = true
		}
	}
	if len(out) == 0 {
		return nil, errors.New("invalid vault action listing")
	}
	return out, nil
}

func vaultProvider(ctx context.Context, write bool) (string, error) {
	for _, app := range []string{"solcrypt", "raypass"} {
		actions, err := vaultActions(ctx, app)
		if err != nil {
			return "", err
		}
		if len(actions) == 0 {
			continue
		}
		if !actions[app+".list"] || !actions[app+".get"] || write && !actions[app+".add"] {
			return "", errors.New("vault actions unavailable or not granted")
		}
		return app, nil
	}
	return "", errors.New("install and authorize SolCrypt")
}

var (
	raypassMu    sync.Mutex
	raypassCache = map[string]string{}
)

// solBin is the sol command (RAYGENT_SOL overrides it).
func solBin() string {
	if b := os.Getenv("RAYGENT_SOL"); b != "" {
		return b
	}
	return "sol"
}

// solCall runs a Sol action for the Raypass key lookup: through the sol command by default,
// through the app API once UseSol gives one (on a phone there is no sol command).
var solCall = solDo

// UseSol makes Raypass lookups go through the app API of link.
func UseSol(link *sollink.Link) {
	vaultActions = func(ctx context.Context, app string) (map[string]bool, error) {
		acts, err := link.API().Actions(ctx, app)
		if err != nil {
			return nil, err
		}
		names := map[string]bool{}
		for _, a := range acts {
			names[a.Name] = true
		}
		return names, nil
	}
	solCall = func(ctx context.Context, action string, args any) (json.RawMessage, error) {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		return link.Call(ctx, action, b, "", 5*time.Minute)
	}
}

// solDo runs `sol do <action> --json --args -` with args as JSON on stdin (never in argv).
func solDo(ctx context.Context, action string, args any) (json.RawMessage, error) {
	in, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, solBin(), "do", action, "--json", "--args", "-")
	cmd.Stdin = bytes.NewReader(in)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		if errors.Is(err, exec.ErrNotFound) {
			msg = "the sol command is not installed"
		}
		return nil, fmt.Errorf("%s: %s", action, msg)
	}
	return json.RawMessage(bytes.TrimSpace(out.Bytes())), nil
}

// unwrap takes a result out of the envelopes sol may put around it.
func unwrap(raw json.RawMessage) json.RawMessage {
	var env map[string]json.RawMessage
	if json.Unmarshal(raw, &env) == nil {
		for _, k := range []string{"result", "output", "data"} {
			if v, ok := env[k]; ok {
				return v
			}
		}
	}
	return raw
}

// RaypassKey returns the password of the Raypass login named name.
func RaypassKey(ctx context.Context, name string) (string, error) {
	raypassMu.Lock()
	defer raypassMu.Unlock()
	if k, ok := raypassCache[name]; ok {
		return k, nil
	}
	app, err := vaultProvider(ctx, false)
	if err != nil {
		return "", err
	}
	raw, err := solCall(ctx, app+".list", map[string]any{"query": name})
	if err != nil {
		return "", raypassHint(err)
	}
	var rows []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(unwrap(raw), &rows); err != nil {
		return "", fmt.Errorf("raypass.list: unexpected answer: %w", err)
	}
	id := ""
	for _, r := range rows {
		if strings.EqualFold(r.Name, name) {
			if id != "" {
				return "", errors.New("ambiguous vault key name")
			}
			id = r.ID
		}
	}
	if id == "" {
		return "", fmt.Errorf("no Raypass item named %q", name)
	}
	raw, err = solCall(ctx, app+".get", map[string]any{"id": id})
	if err != nil {
		return "", raypassHint(err)
	}
	var item struct {
		Pass string `json:"pass"`
	}
	if err := json.Unmarshal(unwrap(raw), &item); err != nil || item.Pass == "" {
		return "", fmt.Errorf("the Raypass item %q has no password", name)
	}
	raypassCache[name] = item.Pass
	return item.Pass, nil
}

// SaveKeyInRaypass stores key as a Raypass login named name (with url) and returns the
// config value that refers to it.
func SaveKeyInRaypass(ctx context.Context, name, url, key string) (string, error) {
	args := map[string]any{"type": "login", "name": name, "pass": key, "folder": "Raygent"}
	if url != "" {
		args["urls"] = []string{url}
	}
	app, err := vaultProvider(ctx, true)
	if err != nil {
		return "", err
	}
	raw, err := solCall(ctx, app+".add", args)
	if err != nil {
		return "", raypassHint(err)
	}
	var result struct{ ID string }
	if json.Unmarshal(unwrap(raw), &result) != nil || result.ID == "" {
		return "", errors.New("vault write unconfirmed; inspect the vault before retrying")
	}
	raypassMu.Lock()
	raypassCache[name] = key
	raypassMu.Unlock()
	return SolCryptPrefix + name, nil
}

func raypassHint(err error) error {
	s := err.Error()
	switch {
	case strings.Contains(s, "not running"):
		return fmt.Errorf("%w (start Sol on this device)", err)
	case strings.Contains(strings.ToLower(s), "locked"):
		return fmt.Errorf("%w (unlock Raypass, then try again)", err)
	case strings.Contains(s, "not installed") || strings.Contains(s, "no such app"):
		return fmt.Errorf("%w (install Raypass, or keep the key on this device)", err)
	}
	return err
}
