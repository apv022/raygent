package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Paths are where this node keeps things. Flags override environment variables,
// which override the defaults.
type Paths struct {
	// AgentDir is the agent/ directory. Env RAYGENT_AGENT_DIR; under Sol,
	// $SOL_APP_DATA/agent; else $XDG_DATA_HOME/raygent/agent.
	AgentDir string
	// ConfigDir holds node-local files that never sync. Env RAYGENT_CONFIG_DIR,
	// default $XDG_CONFIG_HOME/raygent.
	ConfigDir string
	// Secrets is the secrets file. Env RAYGENT_SECRETS, default ConfigDir/secrets.toml.
	// In the container it is the Podman secret at /run/secrets/raygent.
	Secrets string
	// Node is this node's name. Env RAYGENT_NODE, default the hostname.
	Node string
	// StateDir holds what stays on this node: session logs, metrics, saved outputs. Env
	// RAYGENT_STATE_DIR; default AgentDir when that was given, else the data directory.
	// AgentDir (the brain) then defaults to ~/SolDrive/Raygent when there is a SolDrive.
	StateDir string
}

// ConfigFile is agent/config.toml.
func (p Paths) ConfigFile() string { return filepath.Join(p.AgentDir, "config.toml") }

var nodeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ResolvePaths fills in every field left empty.
func ResolvePaths(p Paths) (Paths, error) {
	if p.AgentDir == "" {
		p.AgentDir = os.Getenv("RAYGENT_AGENT_DIR")
	}
	if p.StateDir == "" {
		p.StateDir = os.Getenv("RAYGENT_STATE_DIR")
	}
	if p.StateDir == "" && p.AgentDir != "" {
		p.StateDir = p.AgentDir // one directory, as configured
	}
	if p.StateDir == "" {
		if d := os.Getenv("SOL_APP_DATA"); d != "" {
			p.StateDir = filepath.Join(d, "agent")
		}
	}
	if p.StateDir == "" {
		base := os.Getenv("XDG_DATA_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return p, err
			}
			base = filepath.Join(home, ".local", "share")
		}
		p.StateDir = filepath.Join(base, "raygent", "agent")
	}
	if p.AgentDir == "" {
		if d := SolDrive(); d != "" {
			p.AgentDir = filepath.Join(d, "Raygent") // the brain syncs to every device
		} else {
			p.AgentDir = p.StateDir
		}
	}
	if p.ConfigDir == "" {
		p.ConfigDir = os.Getenv("RAYGENT_CONFIG_DIR")
	}
	if p.ConfigDir == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return p, err
		}
		p.ConfigDir = filepath.Join(dir, "raygent")
		// Under Sol the node-local settings live in the app's data, where the copy Sol bundled
		// until beta 7 kept them (appdata/raygent/config): use them, so its settings carry over.
		// A Raygent installed before that keeps the folder it already has.
		if d := os.Getenv("SOL_APP_DATA"); d != "" {
			sol := filepath.Join(d, "config")
			if !exists(sol) && exists(p.ConfigDir) {
				sol = p.ConfigDir
			}
			p.ConfigDir = sol
		}
	}
	if p.Secrets == "" {
		p.Secrets = os.Getenv("RAYGENT_SECRETS")
	}
	if p.Secrets == "" {
		p.Secrets = filepath.Join(p.ConfigDir, "secrets.toml")
	}
	if p.Node == "" {
		p.Node = os.Getenv("RAYGENT_NODE")
	}
	if p.Node == "" {
		h, err := os.Hostname()
		if err != nil {
			return p, err
		}
		p.Node = h
	}
	if !nodeName.MatchString(p.Node) {
		return p, errors.New("node name " + `"` + p.Node + `"` + " must be lowercase letters, digits and hyphens (set RAYGENT_NODE)")
	}
	var err error
	for _, s := range []*string{&p.AgentDir, &p.ConfigDir, &p.Secrets} {
		if *s, err = filepath.Abs(*s); err != nil {
			return p, err
		}
	}
	// A broad override would scatter synced skills and policy at the drive
	// root or directly in the owner's home. Preserve existing files in place.
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, SolDrive(), filepath.Join(home, "SolDrive")} {
		if root == "" {
			continue
		}
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		for _, dir := range []string{p.AgentDir, p.StateDir} {
			if fi, e := os.Stat(dir); e == nil && os.SameFile(info, fi) {
				return p, errors.New("choose a dedicated Raygent folder for agent and state data, outside the home or SolDrive root. Inspect existing files before changing paths")
			}
		}
	}
	return p, nil
}

// SolDrive is Sol's synced folder (env RAYGENT_SOLDRIVE, else ~/SolDrive) when it exists.
// RAYGENT_SOLDRIVE=off ignores it.
func SolDrive() string {
	d := os.Getenv("RAYGENT_SOLDRIVE")
	if d == "off" {
		return ""
	}
	if d == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		d = filepath.Join(home, "SolDrive")
	}
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d
	}
	return ""
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
