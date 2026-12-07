package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/secrets"
)

// SetupModel points [models.main] in config.toml at baseURL and model, and stores key (when
// not empty) as [keys].main in the secrets file. Other tables in config.toml are kept; the
// file is checked after the edit and restored if it no longer loads.
func SetupModel(p config.Paths, baseURL, model, key string) error {
	return SetupRole(p, config.RoleMain, baseURL, model, key)
}

// SetupRole is SetupModel for any role; the key is stored as [keys].<role>, except that a
// role given no key of its own reuses main's. An empty model for a role other than main
// removes the role (it then falls back to main).
func SetupRole(p config.Paths, role, baseURL, model, key string) error {
	return setupRole(p, role, baseURL, model, key, "")
}

// SetupRoleRaypass is SetupRole with the key stored in Raypass (encrypted, synced to every
// device) instead of this device's secrets file; config.toml then refers to it.
func SetupRoleRaypass(ctx context.Context, p config.Paths, role, baseURL, model, key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("give the key to keep in Raypass")
	}
	host := baseURL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	ref, err := SaveKeyInRaypass(ctx, "Raygent "+role+" key ("+host+")", baseURL, strings.TrimSpace(key))
	if err != nil {
		return err
	}
	return setupRole(p, role, baseURL, model, "", ref)
}

func setupRole(p config.Paths, role, baseURL, model, key, keyRef string) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	baseURL, model = strings.TrimSpace(baseURL), strings.TrimSpace(model)
	if role != config.RoleMain && model == "" {
		return dropRole(p, role)
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("the endpoint must be an http(s) URL, such as https://openrouter.ai/api/v1")
	}
	if model == "" || strings.ContainsAny(model, "\"\n\\") {
		return errors.New("give a model name, such as meta-llama/llama-3.3-70b-instruct:free")
	}
	if _, err := os.Stat(p.ConfigFile()); errors.Is(err, os.ErrNotExist) {
		if err := cmdInit(globals{paths: p}, Env{Stdout: discard{}, Stderr: discard{}}); err != nil {
			return err
		}
	}
	old, err := os.ReadFile(p.ConfigFile())
	if err != nil {
		return err
	}
	// Drop the existing [models.main] table: from its header to the next table header.
	var out []string
	skip := false
	for _, line := range strings.Split(string(old), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "#") {
			skip = t == "[models."+role+"]"
		}
		if !skip {
			out = append(out, line)
		}
	}
	body := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n\n[models." + role + "]\n" +
		fmt.Sprintf("base_url = %q\nmodel = %q\n", baseURL, model)
	keyName := role
	if key == "" && !hasKey(p.Secrets, role) {
		keyName = config.RoleMain
	}
	switch {
	case keyRef != "":
		body += fmt.Sprintf("key = %q\n", keyRef)
	case key != "" || hasKey(p.Secrets, keyName):
		body += fmt.Sprintf("key = %q\n", keyName)
	}
	if err := os.WriteFile(p.ConfigFile(), []byte(body), 0o644); err != nil {
		return err
	}
	if _, err := config.Load(p.ConfigFile()); err != nil {
		_ = os.WriteFile(p.ConfigFile(), old, 0o644)
		return fmt.Errorf("config.toml would not load after the change, so it was left as it was: %w", err)
	}
	if key != "" {
		return secrets.SetKey(p.Secrets, keyName, strings.TrimSpace(key))
	}
	return nil
}

// dropRole removes [models.<role>] from config.toml.
func dropRole(p config.Paths, role string) error {
	old, err := os.ReadFile(p.ConfigFile())
	if err != nil {
		return err
	}
	var out []string
	skip := false
	for _, line := range strings.Split(string(old), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			skip = t == "[models."+role+"]"
		}
		if !skip {
			out = append(out, line)
		}
	}
	return os.WriteFile(p.ConfigFile(), []byte(strings.Join(out, "\n")), 0o644)
}

func hasKey(path, name string) bool {
	s, err := secrets.Load(path)
	if err != nil {
		return false
	}
	_, err = s.Key(name)
	return err == nil
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// setModelName rewrites only the model line of [models.<role>] in config.toml, keeping the
// endpoint, the key name and everything else as it was. The file is checked after the edit
// and restored if it no longer loads.
func setModelName(file, role, name string) error {
	if strings.ContainsAny(name, "\"\n\\") {
		return errors.New("that is not a model name")
	}
	old, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	lines := strings.Split(string(old), "\n")
	in, done := false, false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in = t == "[models."+role+"]"
			continue
		}
		if in && !done && (strings.HasPrefix(t, "model ") || strings.HasPrefix(t, "model=")) {
			lines[i] = fmt.Sprintf("model = %q", name)
			done = true
		}
	}
	if !done {
		return fmt.Errorf("no model line in [models.%s]", role)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return err
	}
	if _, err := config.Load(file); err != nil {
		_ = os.WriteFile(file, old, 0o644)
		return fmt.Errorf("config.toml would not load after the change: %w", err)
	}
	return nil
}
