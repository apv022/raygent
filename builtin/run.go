// Package builtin hosts Raygent inside Sol without a separate executable.
package builtin

import (
	"context"
	"net"
	"path/filepath"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/appcore"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
)

// Run serves one Raygent instance on the host listener. Keep local settings,
// credentials and session logs under app data, outside the synced brain.
func Run(ctx context.Context, api sol.API, ln net.Listener, data string) error {
	defer ln.Close()
	paths, err := config.ResolvePaths(config.Paths{ConfigDir: filepath.Join(data, "config"), StateDir: filepath.Join(data, "agent"), Secrets: filepath.Join(data, "config", "secrets.toml")})
	if err != nil {
		return err
	}
	link := sollink.FromAPI(api, raygent.AppID)
	cli.UseSol(link)
	c, status, err := appcore.New(ctx, paths, link)
	if err != nil {
		return err
	}
	defer c.Close()
	app := solapp.New(api, solapp.Config{Core: c, Status: status, Artifacts: c.Artifacts(), Setup: c.Setup, Learning: c, Settings: c, Remote: remote.Handler(c)})
	if err := app.Start(ctx); err != nil {
		return err
	}
	return sol.ServeListener(ctx, ln, api, app.Handler())
}
