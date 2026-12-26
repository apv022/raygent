package cli

import (
	"github.com/apv022/raygent/internal/mcp"
)

// mcpServers builds the clients of the configured MCP servers. Keys come from the secrets
// file and go only to the server that names them; a server whose key is missing is left out
// with a line in the log, never started without it.
func (l *loaded) mcpServers() *mcp.Manager {
	var out []mcp.Server
	for name, c := range l.cfg.MCP {
		if c.Off {
			continue
		}
		s := mcp.Server{Name: name, Command: c.Command, Args: c.Args, URL: c.URL}
		missing := ""
		key := func(k string) string {
			v, err := l.secrets.Key(k)
			if err != nil || v == "" {
				missing = k
			}
			return v
		}
		for env, k := range c.Env {
			s.Env = append(s.Env, env+"="+key(k))
		}
		if c.Key != "" {
			s.Token = key(c.Key)
		}
		if missing != "" {
			l.log.Warn("MCP server left out: its key is not in the secrets file", "server", name, "key", missing)
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return mcp.New(out...)
}
