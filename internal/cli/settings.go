package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sollink"
)

// Settings are node-local switches the UI can flip; command-line flags can only turn them on.
// Chat uses its own rootless Workbox. Coder shell runs on the runner itself.
type Settings struct {
	// Legacy shell=true was written even without an explicit choice. Ignore it.
	// Shell enables the shell tool with no sandbox (--dev-unsandboxed).
	Shell bool `toml:"coder_host_shell" json:"shell"`
	// Auto allows everything the rules would ask about (--auto).
	Auto bool `toml:"auto" json:"auto"`
	// WorkDir is where the agent works; empty means the directory Raygent started in
	// (~/SolDrive when Sol starts it).
	WorkDir string `toml:"workdir,omitempty" json:"workdir"`
	// Notify posts to the Sol inbox when a task needs the owner, fails or ends after a while.
	NotifyDevice string `toml:"notify_device,omitempty" json:"notify_device"`
	Notify       bool   `toml:"notify" json:"notify"`
	// Offers lets Raygent suggest a task, event, reminder or skill it noticed; OffersPerDay
	// caps them (0: the default). SkillsFromWork is offer, draft or off: what a finished
	// multi-step task may turn into.
	Offers         bool   `toml:"offers" json:"offers"`
	OffersPerDay   int    `toml:"offers_per_day,omitempty" json:"offers_per_day"`
	SkillsFromWork string `toml:"skills_from_work,omitempty" json:"skills_from_work"`
	// Host is the Sol device id whose agent this device uses instead of its own (the phone
	// using the desktop); HostName names it. Empty: this device runs its own agent.
	Host     string `toml:"host,omitempty" json:"host"`
	HostName string `toml:"host_name,omitempty" json:"host_name"`
	// HostAuto is true when Host was picked by discovery, not by the person: discovery may
	// replace it (the anchor came online); an explicit choice is never replaced.
	HostAuto bool `toml:"host_auto,omitempty" json:"host_auto"`
	Local    bool `toml:"local_runner,omitempty" json:"local_runner"`
	// AgentName is what the person calls the agent on screen; empty means Raygent.
	AgentName string `toml:"agent_name,omitempty" json:"agent_name"`
	// AgentIcon is the agent's picture as a PNG data URL (the screen also uses it as the
	// favicon); empty means the default mark. CleanAgentIcon keeps it small and a real PNG.
	AgentIcon string `toml:"agent_icon,omitempty" json:"agent_icon"`
}

// MaxAgentIcon caps the decoded agent picture. The settings screen sends a 128 px PNG,
// which is far smaller; the cap keeps settings.toml and every settings read light.
const MaxAgentIcon = 48 << 10

const pngDataURL = "data:image/png;base64,"

// CleanAgentIcon checks a chosen agent picture: empty (the default) or a base64 PNG data URL
// of at most MaxAgentIcon bytes whose content starts with the PNG signature. Anything else,
// SVG included (it can carry script), is refused.
func CleanAgentIcon(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, pngDataURL) {
		return "", fmt.Errorf("the picture must be a PNG")
	}
	raw, err := base64.StdEncoding.DecodeString(s[len(pngDataURL):])
	if err != nil {
		return "", fmt.Errorf("the picture could not be read")
	}
	if len(raw) > MaxAgentIcon {
		return "", fmt.Errorf("the picture is too large")
	}
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return "", fmt.Errorf("the picture must be a PNG")
	}
	return s, nil
}

// CleanAgentName trims a chosen agent name and refuses one that is too long or holds control
// characters. Empty means the default name.
func CleanAgentName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 40 {
		return "", fmt.Errorf("keep the name to 40 characters")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("the name can't hold control characters")
		}
	}
	return s, nil
}

// CleanSkillsFromWork checks the choice for finished work.
func CleanSkillsFromWork(s string) (string, error) {
	switch s {
	case learn.SkillsOffer, learn.SkillsDraft, learn.SkillsOff:
		return s, nil
	}
	return "", fmt.Errorf("choose offer, draft or off")
}

func settingsFile(p config.Paths) string { return filepath.Join(p.ConfigDir, "settings.toml") }

// LoadSettings reads ConfigDir/settings.toml; new installations require explicit host shell opt-in.
func LoadSettings(p config.Paths) Settings {
	s := Settings{Auto: true, Notify: true, Offers: true, SkillsFromWork: learn.SkillsOffer}
	if p, err := config.ResolvePaths(p); err == nil {
		_, _ = toml.DecodeFile(settingsFile(p), &s)
	}
	return s
}

// SaveSettings writes ConfigDir/settings.toml.
func SaveSettings(p config.Paths, s Settings) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.ConfigDir, 0o700); err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString("# Set from Raygent's settings panel.\n")
	if err := toml.NewEncoder(&b).Encode(s); err != nil {
		return err
	}
	return os.WriteFile(settingsFile(p), b.Bytes(), 0o600)
}

// Explain answers `rules explain` for args (as on the command line) and returns its text.
func Explain(p config.Paths, args []string) (string, error) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return "", err
	}
	cfg, err := rulesConfig(p)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	for i, a := range args {
		if home != "" && (a == "~" || strings.HasPrefix(a, "~/")) {
			args[i] = home + a[1:]
		}
	}
	var out bytes.Buffer
	err = cmdRulesExplain(cfg, p.Node, args, Env{Stdout: &out, Stderr: &out})
	return strings.TrimSpace(out.String()), err
}

// RuleFile is one editable file of the ruleset.
type RuleFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// RuleFiles lists agent/rules/*.toml.
func RuleFiles(p config.Paths) ([]RuleFile, error) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return nil, err
	}
	ms, _ := filepath.Glob(filepath.Join(p.AgentDir, "rules", "*.toml"))
	sort.Strings(ms)
	var out []RuleFile
	for _, m := range ms {
		b, err := os.ReadFile(m)
		if err != nil {
			return nil, err
		}
		out = append(out, RuleFile{Name: filepath.Base(m), Text: string(b)})
	}
	return out, nil
}

// SaveRuleFile replaces one rules file, then checks the whole ruleset (parse, lint and
// tests.toml); if it fails, the old file is put back and the error returned.
func SaveRuleFile(p config.Paths, name, text string) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	if name != filepath.Base(name) || !strings.HasSuffix(name, ".toml") || strings.HasPrefix(name, ".") {
		return errors.New("a rules file is a name ending in .toml")
	}
	f := filepath.Join(p.AgentDir, "rules", name)
	old, oldErr := os.ReadFile(f)
	if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
		return err
	}
	cfg, err := rulesConfig(p)
	if err == nil {
		err = rules.New(cfg).Reload()
	}
	if err != nil {
		if oldErr == nil {
			_ = os.WriteFile(f, old, 0o644)
		} else {
			_ = os.Remove(f)
		}
		return fmt.Errorf("not saved, the ruleset would not load: %w", err)
	}
	return nil
}

// AgentMD returns agent/AGENT.md.
func AgentMD(p config.Paths) string {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(p.AgentDir, "AGENT.md"))
	return string(b)
}

// SaveAgentMD replaces agent/AGENT.md.
func SaveAgentMD(p config.Paths, text string) error {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return err
	}
	if len(text) > 64<<10 {
		return errors.New("AGENT.md is limited to 64 KiB")
	}
	return os.WriteFile(filepath.Join(p.AgentDir, "AGENT.md"), []byte(text), 0o644)
}

// ModelOf returns the configured model for role, without falling back to main.
func ModelOf(p config.Paths, role string) (config.ModelConfig, bool) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return config.ModelConfig{}, false
	}
	cfg, err := loadConfig(p)
	if err != nil {
		return config.ModelConfig{}, false
	}
	m, ok := cfg.Models[role]
	return m, ok
}

// SolLink connects a program Sol did not start to the owner's Sol, quietly giving up (nil) when
// Sol is not installed or not running, or RAYGENT_SOL=off.
func SolLink(ctx context.Context, p config.Paths) *sollink.Link {
	if os.Getenv("RAYGENT_SOL") == "off" {
		return nil
	}
	p, err := config.ResolvePaths(p)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	l, err := sollink.Connect(ctx, p.ConfigDir)
	if err != nil {
		return nil
	}
	return l
}
