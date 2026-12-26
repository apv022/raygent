package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/chatgpt"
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
	return SetupRoleOptions(p, role, baseURL, model, key, ModelOptions{})
}

// ModelOptions distinguishes omitted fields (keep settings on the same endpoint)
// from explicitly resetting a choice to automatic or provider defaults.
type ModelOptions struct {
	API, ReasoningEffort string
	// Provider is openai (any OpenAI-compatible endpoint), anthropic or google. Empty keeps the
	// saved one on the same endpoint, else goes by the endpoint (see providerFor).
	Provider string
	runner   bool // for the node-local main table, which has no other role beside it
}

// providerFor is the provider of an endpoint being set up: the one asked for, the one a role was
// saved with for this endpoint, or the vendor whose own address it is. "" is OpenAI-compatible.
func providerFor(p config.Paths, role, base, asked string) string {
	switch asked {
	case "openai":
		return ""
	case "":
	default:
		return asked
	}
	for _, r := range []string{role, config.RoleMain, config.RoleCheap} {
		if m, ok := ModelOf(p, r); ok && m.Provider != config.ProviderChatGPT && sameEndpoint(m.BaseURL, base) {
			return m.Provider
		}
	}
	return config.NativeProvider(base)
}

func (o ModelOptions) table(p config.Paths, role, base, model string) (string, error) {
	var m config.ModelConfig
	old, ok := ModelOf(p, role)
	if ok && old.Provider != config.ProviderChatGPT && sameEndpoint(old.BaseURL, base) {
		m = old
	}
	if old.Model != model {
		m.ContextWindow = 0 // it was the other model's
	}
	m.Fallback = old.Fallback
	m.Provider = providerFor(p, role, base, o.Provider)
	if o.API != "" {
		m.API = o.API
	}
	if m.API == "auto" {
		m.API = ""
	}
	if o.ReasoningEffort != "" {
		m.ReasoningEffort = o.ReasoningEffort
	}
	if m.ReasoningEffort == "default" {
		m.ReasoningEffort = ""
	}
	if m.Native() {
		m.API = "" // they have one API each
	} else if m.Provider != "" {
		return "", errors.New("choose openai, anthropic or google as the provider")
	}
	if m.ValidateProtocol() != nil {
		return "", errors.New("choose a valid API protocol and reasoning effort")
	}
	var table string
	if m.Provider != "" {
		table += fmt.Sprintf("provider = %q\n", m.Provider)
	}
	if m.ContextWindow != 0 {
		table += fmt.Sprintf("context_window = %d\n", m.ContextWindow)
	}
	if m.Fallback != "" && role == config.RoleMain && !o.runner {
		table += fmt.Sprintf("fallback = %q\n", m.Fallback)
	}
	if m.API != "" {
		table += fmt.Sprintf("api = %q\n", m.API)
	}
	if m.ReasoningEffort != "" {
		table += fmt.Sprintf("reasoning_effort = %q\n", m.ReasoningEffort)
	}
	if m.MaxTokens != 0 {
		table += fmt.Sprintf("max_tokens = %d\n", m.MaxTokens)
	}
	if m.StreamUsage != nil {
		table += fmt.Sprintf("stream_usage = %t\n", *m.StreamUsage)
	}
	if m.InsecureHTTP {
		table += "insecure_http = true\n"
	}
	return table, nil
}

func SetupRoleOptions(p config.Paths, role, baseURL, model, key string, o ModelOptions) error {
	return setupRole(p, role, baseURL, model, key, "", o)
}

// SetupRoleRaypass is SetupRole with the key stored in Raypass (encrypted, synced to every
// device) instead of this device's secrets file; config.toml then refers to it.
func SetupRoleRaypass(ctx context.Context, p config.Paths, role, baseURL, model, key string) error {
	return SetupRoleRaypassOptions(ctx, p, role, baseURL, model, key, ModelOptions{})
}

func SetupRoleRaypassOptions(ctx context.Context, p config.Paths, role, baseURL, model, key string, o ModelOptions) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	if hasKey(p.Secrets, role) {
		return errors.New("a local key would override this SolCrypt key. Keep the local key or remove the local override before linking SolCrypt")
	}
	if modelFile(p, role) == planFile(p) {
		return errors.New("restore the runner API settings before linking a SolCrypt key")
	}
	if _, err := o.table(p, role, baseURL, strings.TrimSpace(model)); err != nil {
		return err
	}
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
	return setupRole(p, role, baseURL, model, "", ref, o)
}

func setupRole(p config.Paths, role, baseURL, model, key, keyRef string, o ModelOptions) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	baseURL, model = strings.TrimSpace(baseURL), strings.TrimSpace(model)
	if role != config.RoleMain && model == "" {
		return dropRole(p, role)
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return errors.New("the endpoint must be an http(s) URL, such as https://openrouter.ai/api/v1")
	}
	if model == "" || strings.ContainsAny(model, "\"\n\\") {
		return errors.New("give a model name, such as meta-llama/llama-3.3-70b-instruct:free")
	}
	if modelFile(p, role) == planFile(p) {
		// Never replace a plan table with API fields or copy a sign-in token.
		if keyRef != "" || !SetupRunnerModelOptions(context.Background(), p, baseURL, model, key, false, o) {
			return errors.New("could not save the runner API model")
		}
		return nil
	}
	if _, err := os.Stat(p.ConfigFile()); errors.Is(err, os.ErrNotExist) {
		if err := cmdInit(globals{paths: p}, Env{Stdout: discard{}, Stderr: discard{}}); err != nil {
			return err
		}
	}
	extra, err := o.table(p, role, baseURL, strings.TrimSpace(model))
	if err != nil {
		return err
	}
	table := fmt.Sprintf("base_url = %q\nmodel = %q\n", baseURL, model) + extra
	keyName := role
	switch {
	case keyRef != "":
		table += fmt.Sprintf("key = %q\n", keyRef)
	case key != "":
		// Another role or the shared brain may still reference the previous
		// credential. Never repurpose it for a different provider.
		old, ok := ModelOf(p, role)
		if modelFile(p, role) == runnerFile(p) || (ok && !sameEndpoint(old.BaseURL, baseURL)) || (hasKey(p.Secrets, role) && (!ok || old.Key != role)) {
			keyName = fmt.Sprintf("%s-%x", role, sha256.Sum256([]byte(baseURL)))
		}
		table += fmt.Sprintf("key = %q\n", keyName)
	default:
		// No key typed: keep the credential the role already has (a Raypass reference or a
		// key on this device) only for the endpoint it was given for. A changed endpoint
		// needs the key again, so a saved key is never sent somewhere new.
		saved, err := savedKey(p, role, baseURL)
		if err != nil {
			return err
		}
		if saved != "" {
			table += fmt.Sprintf("key = %q\n", saved)
		}
	}
	if err := replaceRole(p, role, table); err != nil {
		return err
	}
	if key != "" {
		return secrets.SetKey(p.Secrets, keyName, strings.TrimSpace(key))
	}
	return nil
}

// savedKey is the key value role keeps when it is saved for baseURL with no key typed: its own
// (or, for a role without one, main's) when that was saved for the same endpoint; "" when
// none was saved. A key saved for another endpoint is an error: type the key for the new one.
func savedKey(p config.Paths, role, baseURL string) (string, error) {
	c, err := loadConfig(p)
	if err != nil {
		return "", nil // no config yet: nothing saved
	}
	from := role
	prev, ok := c.Models[role]
	if !ok || prev.Provider == config.ProviderChatGPT {
		if role == config.RoleMain {
			return "", nil
		}
		from, prev, ok = config.RoleMain, c.Models[config.RoleMain], true
		if prev.Provider == config.ProviderChatGPT {
			return "", nil
		}
	}
	if !ok || prev.Key == "" {
		if from == role && hasKey(p.Secrets, role) && sameEndpoint(prev.BaseURL, baseURL) {
			return role, nil // a key set on this device without a config line (older setups)
		}
		return "", nil
	}
	if sameEndpoint(prev.BaseURL, baseURL) {
		return prev.Key, nil
	}
	if from != role {
		return "", nil // main's key stays with main's endpoint; this role has none
	}
	return "", fmt.Errorf("the endpoint changed from %s to %s: type the API key for the new endpoint (the saved key is only sent to %s)",
		hostOf(prev.BaseURL), hostOf(baseURL), hostOf(prev.BaseURL))
}

// sameEndpoint compares two base URLs, ignoring a trailing slash and the case of the host.
func sameEndpoint(a, b string) bool {
	ua, ea := url.Parse(strings.TrimRight(strings.TrimSpace(a), "/"))
	ub, eb := url.Parse(strings.TrimRight(strings.TrimSpace(b), "/"))
	if ea != nil || eb != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host) &&
		ua.EscapedPath() == ub.EscapedPath() && ua.User == nil && ub.User == nil &&
		ua.RawQuery == "" && ub.RawQuery == "" && ua.Fragment == "" && ub.Fragment == "" &&
		!ua.ForceQuery && !ub.ForceQuery
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}

// replaceRole writes table as [models.<role>] in config.toml, replacing the old table, and
// keeps the old file when the new one would not load.
func replaceRole(p config.Paths, role, table string) error {
	file := modelFile(p, role)
	old, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	// Drop the existing table: from its header to the next table header.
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
	body := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n\n[models." + role + "]\n" + table
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		return err
	}
	if _, err := config.Load(file); err != nil {
		_ = os.WriteFile(file, old, 0o644)
		return fmt.Errorf("config.toml would not load after the change, so it was left as it was: %w", err)
	}
	return nil
}

// SetupRoleChatGPT makes role use the ChatGPT sign-in (provider "chatgpt") with model. No key is
// written or kept for the role: it never falls back to one. A role that already used the
// sign-in keeps its issuer and endpoint (tests point them at a mock).
func SetupRoleChatGPT(p config.Paths, role, model string) error {
	return SetupRoleChatGPTAt(p, role, model, "", "")
}

// SetupRoleChatGPTAt is SetupRoleChatGPT with an issuer and endpoint (a mock's, in tests and
// the dev server); empty keeps the role's own, else the defaults.
func SetupRoleChatGPTAt(p config.Paths, role, model, issuer, api string) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	model = strings.TrimSpace(model)
	if model == "" || strings.ContainsAny(model, "\"\n\\") {
		return errors.New("give the model your ChatGPT plan offers, such as gpt-5")
	}
	if _, err := os.Stat(p.ConfigFile()); errors.Is(err, os.ErrNotExist) {
		if err := cmdInit(globals{paths: p}, Env{Stdout: discard{}, Stderr: discard{}}); err != nil {
			return err
		}
	}
	table := fmt.Sprintf("provider = %q\nmodel = %q\n", config.ProviderChatGPT, model)
	if issuer == "" || api == "" {
		if c, err := config.Load(p.ConfigFile()); err == nil {
			if m, err := c.Model(role); err == nil && m.Provider == config.ProviderChatGPT {
				if issuer == "" {
					issuer = m.Issuer
				}
				if api == "" && m.BaseURL != chatgpt.DefaultAPI {
					api = m.BaseURL
				}
			}
		}
	}
	if issuer != "" {
		table += fmt.Sprintf("issuer = %q\n", issuer)
	}
	if api != "" {
		table += fmt.Sprintf("base_url = %q\n", api)
	}
	return replaceRole(p, role, table)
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
		if key, val, ok := strings.Cut(t, "="); ok && strings.TrimSpace(key) == "fallback" && strings.TrimSpace(val) == fmt.Sprintf("%q", role) {
			continue // main can't fall back to a role that is gone
		}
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
	in, done, same, window := false, false, false, -1
	var out []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in = t == "[models."+role+"]"
		}
		if key, val, ok := strings.Cut(t, "="); ok && in {
			switch strings.TrimSpace(key) {
			case "model":
				if !done {
					same = strings.TrimSpace(val) == fmt.Sprintf("%q", name)
					line, done = fmt.Sprintf("model = %q", name), true
				}
			case "context_window":
				window = len(out)
			}
		}
		out = append(out, line)
	}
	if window >= 0 && !same { // it was the other model's
		out = slices.Delete(out, window, window+1)
	}
	if !done {
		return fmt.Errorf("no model line in [models.%s]", role)
	}
	if err := os.WriteFile(file, []byte(strings.Join(out, "\n")), 0o644); err != nil {
		return err
	}
	if _, err := config.Load(file); err != nil {
		_ = os.WriteFile(file, old, 0o644)
		return fmt.Errorf("config.toml would not load after the change: %w", err)
	}
	return nil
}
