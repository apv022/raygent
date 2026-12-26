// Package config loads agent/config.toml (synced, no secrets, no permissions) and
// resolves the node-local paths.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Model roles. cheap and compaction fall back to main when not configured.
const (
	RoleMain       = "main"
	RoleCheap      = "cheap"
	RoleCompaction = "compaction"
)

var knownRoles = map[string]bool{RoleMain: true, RoleCheap: true, RoleCompaction: true}

// Config is the parsed agent/config.toml.
type Config struct {
	// DefaultTarget is the suggested node for "run this while I'm away" and new schedules.
	DefaultTarget string                 `toml:"default_target"`
	Models        map[string]ModelConfig `toml:"models"`
	Limits        Limits                 `toml:"limits"`
	// Prices are USD per million tokens, keyed by model name.
	Prices map[string]Price `toml:"prices"`
	// Hand maps a handed-over folder's name to its path (spec section 5).
	Hand map[string]string `toml:"hand"`
	// Web configures the web_search and web_read grants.
	Web Web `toml:"web"`
	// Runner configures the run grant's disposable Podman container.
	Runner Runner `toml:"runner"`
	// MCP are tool servers the owner added, by name ([mcp.<name>]). None by default.
	MCP map[string]MCPServer `toml:"mcp"`
}

// MCPServer is one Model Context Protocol server: a command run on this node as the owner, or
// a URL. It starts when one of its tools is first used.
type MCPServer struct {
	Command string   `toml:"command"`
	Args    []string `toml:"args"`
	// Env maps environment variables of the command to names in [keys] of the secrets file.
	Env map[string]string `toml:"env"`
	URL string            `toml:"url"`
	// Key names an entry in [keys], sent to url as a bearer token.
	Key string `toml:"key"`
	Off bool   `toml:"off"`
}

var mcpName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func (m MCPServer) validate() error {
	if (m.Command == "") == (m.URL == "") {
		return errors.New("give either command or url")
	}
	if m.Command != "" {
		if m.Key != "" {
			return errors.New("key is for url; give a command its keys with env")
		}
		return nil
	}
	if len(m.Args) > 0 || len(m.Env) > 0 {
		return errors.New("args and env are for command")
	}
	u, err := url.Parse(m.URL)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return errors.New("url must be https (or loopback http), without credentials in it")
	}
	return nil
}

// Web configures the web grants. There is no paid search API: search_url names a
// SearXNG-compatible JSON endpoint (self-hosted, or a public instance the owner chooses).
type Web struct {
	SearchURL string `toml:"search_url"`
	// AllowLocal lists addresses web_search and web_read may reach although they are loopback
	// or private (and over plain http): a SearXNG on the owner's own network, or test servers.
	AllowLocal []string `toml:"allow_local"`
}

// Runner configures the host's workbox (the run grant). The podman command comes from
// RAYGENT_PODMAN or PATH.
type Runner struct {
	// Image is the workbox image; default Debian stable with Python (runner.DefaultImage).
	Image string `toml:"image"`
	// Network gives the workbox network access; off by default.
	Network bool `toml:"network"`
	// Omission means internet for new Coder projects only. An explicit false remains binding.
	NetworkSet bool `toml:"-"`
	// Preview lets the agent start a local preview server for a page it built, in a separate
	// container whose one port is published on 127.0.0.1 only. Off by default.
	Preview bool `toml:"preview"`
}

// ModelConfig is one role's model endpoint.
type ModelConfig struct {
	// Provider is "" (an OpenAI-compatible endpoint and a key), "anthropic" or "google" (their
	// own APIs with a key; base_url defaults to theirs), or "chatgpt":
	// opt-in "Sign in with ChatGPT", where the owner's plan pays through the Responses API.
	// With chatgpt, base_url defaults to https://api.openai.com/v1 and key must be empty: the
	// sign-in's tokens live in the node-local config directory, never in config.toml.
	Provider string `toml:"provider"`
	// Issuer is the sign-in issuer for provider "chatgpt" (default https://auth.openai.com);
	// tests point it at a local mock.
	Issuer  string `toml:"issuer"`
	BaseURL string `toml:"base_url"`
	Model   string `toml:"model"`
	// Key names an entry in [keys] of the secrets file. Empty means no auth header.
	Key string `toml:"key"`
	// MaxTokens caps one answer; zero is the provider's or adapter's default.
	MaxTokens int `toml:"max_tokens"`
	// ContextWindow is the model's context size in tokens. Zero asks the built-in table, then
	// the endpoint. Set it for a local model whose server was started with a smaller window.
	ContextWindow int `toml:"context_window"`
	// Fallback, on [models.main] only, names another configured role whose model answers while
	// this one's provider is down. Never used for a used-up plan, a refusal or a wrong key.
	Fallback string `toml:"fallback"`
	// StreamUsage asks the server for token usage in the stream. Default true;
	// turn off for servers that reject stream_options.
	StreamUsage *bool `toml:"stream_usage"`
	// InsecureHTTP allows plain http to a host other than loopback.
	InsecureHTTP bool `toml:"insecure_http"`
	// API selects chat or responses. Empty selects automatically for known
	// reasoning models on the official OpenAI endpoint and chat elsewhere.
	API string `toml:"api"`
	// ReasoningEffort is sent as the request's reasoning effort when set (none, minimal, low,
	// medium, high, xhigh, max). Empty sends none, except GPT-6 Luna with tools on OpenAI's Chat
	// Completions, which gets "none" (the only effort it takes with tools there).
	ReasoningEffort string `toml:"reasoning_effort"`
}

// APIResponses is ModelConfig.API for the Responses API.
const APIResponses = "responses"

// ProviderChatGPT is the "Sign in with ChatGPT" provider.
const ProviderChatGPT = "chatgpt"

// ProviderAnthropic and ProviderGoogle speak the vendors' own APIs.
const (
	ProviderAnthropic = "anthropic"
	ProviderGoogle    = "google"
)

// defaultBase is each provider's own endpoint.
var defaultBase = map[string]string{
	ProviderChatGPT:   "https://api.openai.com/v1",
	ProviderAnthropic: "https://api.anthropic.com",
	ProviderGoogle:    "https://generativelanguage.googleapis.com",
}

// DefaultBaseURL is provider's own endpoint, "" when it has none.
func DefaultBaseURL(provider string) string { return defaultBase[provider] }

// Native reports whether the provider has its own API, used with a key.
func (m ModelConfig) Native() bool {
	return m.Provider == ProviderAnthropic || m.Provider == ProviderGoogle
}

// NativeProvider is the provider whose own endpoint base is, "" for any other. Their
// OpenAI-compatible endpoints have a path (/v1, /v1beta/openai) and are not matched.
func NativeProvider(base string) string {
	base = strings.ToLower(strings.TrimRight(strings.TrimSpace(base), "/"))
	for _, p := range []string{ProviderAnthropic, ProviderGoogle} {
		if base == defaultBase[p] {
			return p
		}
	}
	return ""
}

// WantsStreamUsage reports whether to request usage in the stream.
func (m ModelConfig) WantsStreamUsage() bool { return m.StreamUsage == nil || *m.StreamUsage }

// Limits pause runaway work (spec section 4). At a limit the task keeps everything and the
// owner's "continue" starts a fresh budget. Tokens count input the provider did not serve
// from its cache, plus output. Seconds count working time, not waiting for the owner.
type Limits struct {
	MaxIterations  int `toml:"max_iterations"`
	MaxTaskTokens  int `toml:"max_task_tokens"`
	MaxTaskSeconds int `toml:"max_task_seconds"`
	DailyTokens    int `toml:"daily_tokens"`
	// ResumeInterrupted lets work cut off by a restart go on by itself. Default true.
	ResumeInterrupted *bool `toml:"resume_interrupted"`
}

// ResumesInterrupted reports whether interrupted work goes on after a restart.
func (l Limits) ResumesInterrupted() bool { return l.ResumeInterrupted == nil || *l.ResumeInterrupted }

// Price is USD per million tokens.
type Price struct {
	Input       float64  `toml:"input"`
	CachedInput *float64 `toml:"cached_input"`
	Output      float64  `toml:"output"`
}

// DefaultLimits are used for any limit left at zero.
var DefaultLimits = Limits{
	MaxIterations:  400,
	MaxTaskTokens:  8_000_000,
	MaxTaskSeconds: 4 * 3600,
	DailyTokens:    40_000_000,
}

// Older versions wrote their defaults into every new config.toml, where they look like a
// choice of the owner. Exactly these values mean "the default" (raygent init up to 0.3.32,
// and the box script).
var oldLimits = struct{ iterations, taskTokens, taskSeconds, dailyTokens []int }{
	[]int{50, 80}, []int{1_000_000}, []int{1800, 3600}, []int{10_000_000},
}

// Load reads and validates config.toml at path. Unknown keys are errors, so a
// typo never silently falls back to a default.
func Load(path string) (*Config, error) {
	var c Config
	md, err := toml.DecodeFile(path, &c)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no config at %s (run `raygent init` first)", path)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	c.Runner.NetworkSet = md.IsDefined("runner", "network")
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	for role, m := range c.Models {
		if m.BaseURL == "" && defaultBase[m.Provider] != "" {
			m.BaseURL = defaultBase[m.Provider]
			c.Models[role] = m
		}
	}
	for _, o := range []struct {
		v   *int
		old []int
	}{{&c.Limits.MaxIterations, oldLimits.iterations}, {&c.Limits.MaxTaskTokens, oldLimits.taskTokens},
		{&c.Limits.MaxTaskSeconds, oldLimits.taskSeconds}, {&c.Limits.DailyTokens, oldLimits.dailyTokens}} {
		if slices.Contains(o.old, *o.v) {
			*o.v = 0
		}
	}
	d := DefaultLimits
	if c.Limits.MaxIterations == 0 {
		c.Limits.MaxIterations = d.MaxIterations
	}
	if c.Limits.MaxTaskTokens == 0 {
		c.Limits.MaxTaskTokens = d.MaxTaskTokens
	}
	if c.Limits.MaxTaskSeconds == 0 {
		c.Limits.MaxTaskSeconds = d.MaxTaskSeconds
	}
	if c.Limits.DailyTokens == 0 {
		c.Limits.DailyTokens = d.DailyTokens
	}
}

// Validate checks the parts of the config that can be checked without the network.
func (c *Config) Validate() error {
	roles := make([]string, 0, len(c.Models))
	for r := range c.Models {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, role := range roles {
		if !knownRoles[role] {
			return fmt.Errorf("[models.%s]: unknown role (want main, cheap or compaction)", role)
		}
		if err := c.Models[role].validate(); err != nil {
			return fmt.Errorf("[models.%s]: %w", role, err)
		}
		if f := c.Models[role].Fallback; f != "" {
			if _, ok := c.Models[f]; role != RoleMain || f == RoleMain || !ok {
				return fmt.Errorf("[models.%s]: fallback %q must be on main and name another configured role (cheap or compaction)", role, f)
			}
		}
	}
	for name, m := range c.MCP {
		if !mcpName.MatchString(name) {
			return fmt.Errorf("[mcp.%s]: use a short lower-case name", name)
		}
		if err := m.validate(); err != nil {
			return fmt.Errorf("[mcp.%s]: %w", name, err)
		}
	}
	l := c.Limits
	if l.MaxIterations < 0 || l.MaxTaskTokens < 0 || l.MaxTaskSeconds < 0 || l.DailyTokens < 0 {
		return errors.New("[limits]: values must not be negative")
	}
	for name, p := range c.Prices {
		if p.Input < 0 || p.Output < 0 || (p.CachedInput != nil && *p.CachedInput < 0) {
			return fmt.Errorf("[prices.%q]: prices must not be negative", name)
		}
	}
	for name, p := range c.Hand {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("[hand] %s: path %q must be absolute", name, p)
		}
	}
	return nil
}

func (m ModelConfig) validate() error {
	if m.Model == "" {
		return errors.New("model is required")
	}
	if m.ContextWindow < 0 || m.ContextWindow > 0 && m.ContextWindow < 8000 {
		return errors.New("context_window must be at least 8000 tokens")
	}
	if err := m.ValidateProtocol(); err != nil {
		return err
	}
	return m.validateProvider()
}

// ValidateProtocol checks the API and effort before a settings save can touch a credential.
func (m ModelConfig) ValidateProtocol() error {
	switch m.API {
	case "", "chat", APIResponses:
	default:
		return fmt.Errorf(`api %q: want "chat" or "responses"`, m.API)
	}
	switch m.ReasoningEffort {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("reasoning_effort %q: want none, minimal, low, medium, high, xhigh or max", m.ReasoningEffort)
	}
	return nil
}

func (m ModelConfig) validateProvider() error {
	if m.MaxTokens < 0 || m.ContextWindow < 0 {
		return errors.New("max_tokens and context_window must not be negative")
	}
	switch m.Provider {
	case "":
	case ProviderAnthropic, ProviderGoogle:
		if m.API != "" {
			return fmt.Errorf("provider %q has one API of its own: remove api", m.Provider)
		}
	case ProviderChatGPT:
		if m.Key != "" {
			return errors.New(`provider "chatgpt" uses the ChatGPT sign-in, not a key: remove key (no API key is used or fallen back to)`)
		}
		if m.Issuer != "" {
			if u, err := url.Parse(m.Issuer); err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
				return fmt.Errorf("issuer %q must be an https URL (or loopback http for tests)", m.Issuer)
			}
		}
		if m.BaseURL == "" {
			return nil
		}
	default:
		return fmt.Errorf(`provider %q: want "", "anthropic", "google" or "chatgpt"`, m.Provider)
	}
	if m.BaseURL == "" {
		if m.Native() {
			return nil
		}
		return errors.New("base_url is required")
	}
	u, err := url.Parse(m.BaseURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("base_url %q is not a URL", m.BaseURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !m.InsecureHTTP && !isLoopback(u.Hostname()) {
			return fmt.Errorf("base_url %q uses plain http to a non-loopback host; use https or set insecure_http = true", m.BaseURL)
		}
	default:
		return fmt.Errorf("base_url %q: scheme must be https or http", m.BaseURL)
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Model returns the endpoint for role, falling back to main.
func (c *Config) Model(role string) (ModelConfig, error) {
	if m, ok := c.Models[role]; ok {
		return m, nil
	}
	if m, ok := c.Models[RoleMain]; ok {
		return m, nil
	}
	return ModelConfig{}, errors.New("no [models.main] in config.toml")
}

// ProviderHosts returns the host of every configured model endpoint, sorted
// and without duplicates. The rules engine's fetch floor never reaches them.
func (c *Config) ProviderHosts() []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range c.Models {
		// The ChatGPT sign-in's issuer holds the tokens' other end: fetch never reaches it either.
		for _, raw := range []string{m.BaseURL, m.Issuer, map[bool]string{true: "https://auth.openai.com"}[m.Provider == ProviderChatGPT]} {
			u, err := url.Parse(raw)
			if raw == "" || err != nil || u.Hostname() == "" || seen[u.Hostname()] {
				continue
			}
			seen[u.Hostname()] = true
			out = append(out, u.Hostname())
		}
	}
	sort.Strings(out)
	return out
}

// Price returns the price for model, if one is configured.
func (c *Config) Price(model string) (Price, bool) {
	p, ok := c.Prices[model]
	return p, ok
}
