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
)

// Keys can live in Raypass, Sol's end-to-end encrypted password manager, so they sync to every
// device without ever being written in the clear: config.toml says key = "raypass:<item name>"
// and Raygent asks Raypass for that login's password through `sol do`. The key is kept in
// memory only, for the life of the process.

// RaypassPrefix marks a key held in Raypass.
const RaypassPrefix = "raypass:"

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
	raw, err := solDo(ctx, "raypass.list", map[string]any{"query": name})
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
			id = r.ID
			break
		}
	}
	if id == "" {
		return "", fmt.Errorf("no Raypass item named %q", name)
	}
	raw, err = solDo(ctx, "raypass.get", map[string]any{"id": id})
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
	if _, err := solDo(ctx, "raypass.add", args); err != nil {
		return "", raypassHint(err)
	}
	raypassMu.Lock()
	raypassCache[name] = key
	raypassMu.Unlock()
	return RaypassPrefix + name, nil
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
