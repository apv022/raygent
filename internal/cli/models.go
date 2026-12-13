package cli

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/apv022/raygent/internal/config"
)

// ListModelsFor lists the models advertised by baseURL for the settings panel, before anything
// is saved. Only a key meant for that endpoint is sent: typedKey (entered for this selection),
// else the saved key of a role (role first, then the other one) whose saved endpoint is exactly
// baseURL. A saved key never goes to a different endpoint, and nothing is written. It reads the
// endpoint's GET /models only, which costs nothing; there is no inference call.
func ListModelsFor(ctx context.Context, p config.Paths, role, baseURL, typedKey string) ([]string, error) {
	base := normBase(baseURL)
	if base == "" {
		return nil, errors.New("give the endpoint's URL")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, errors.New("the endpoint must start with http:// or https://")
	}
	key := strings.TrimSpace(typedKey)
	if key == "" {
		key = savedKeyFor(p, role, base)
	}
	return listModels(ctx, base, key)
}

// normBase is the form two endpoints are compared in: trimmed, without a trailing slash.
func normBase(u string) string { return strings.TrimRight(strings.TrimSpace(u), "/") }

// savedKeyFor is the saved key of the first role whose saved endpoint is base, or "".
func savedKeyFor(p config.Paths, role, base string) string {
	roles := []string{role, config.RoleMain, config.RoleCheap}
	l, err := load(globals{paths: p}, Env{Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return ""
	}
	for _, r := range roles {
		m, ok := l.cfg.Models[r]
		if !ok || m.Provider != "" || normBase(m.BaseURL) != base {
			continue
		}
		c, _, err := l.client(r)
		if err != nil {
			continue
		}
		return c.APIKey
	}
	return ""
}
