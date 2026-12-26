package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/remote"
)

// cmdDoctor prints what Raygent can use here, from the running app when there is one (its Sol
// permissions are the ones chats have), else from this terminal's own connection. The agent
// gets the same Sol report from sol_find with check.
func cmdDoctor(ctx context.Context, g globals, env Env) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out := env.Stdout
	var app *remote.Client
	if g.paths == (config.Paths{}) {
		c, info, err := localcli.Connect(ctx)
		if err != nil {
			fmt.Fprintf(out, "Raygent app: not reachable (%v)\n", err)
		}
		if app = c; app != nil {
			fmt.Fprintf(out, "Raygent app: running, version %s\n", info.Version)
			fmt.Fprintf(out, "Tasks run on: %s\n", info.Node)
			model := "not set up. Choose one in Settings"
			if info.ModelConfigured {
				model = info.Model
			}
			fmt.Fprintf(out, "Model: %s\n", model)
		}
	}
	if app == nil {
		st := LoadSettings(g.paths)
		where := "this device"
		if st.Host != "" && !st.Local {
			where = st.HostName + " (chosen " + map[bool]string{true: "automatically", false: "by you"}[st.HostAuto] + ")"
		}
		fmt.Fprintf(out, "Raygent app: not running here. This is the terminal's own view.\nTasks run on: %s\n", where)
	}
	if p, err := config.ResolvePaths(g.paths); err == nil {
		if cfg, err := loadConfig(p); err == nil {
			box, _ := chatWorkbox(p, cfg)
			if err := box.Status(ctx); err != nil {
				fmt.Fprintf(out, "Shell on this device: not working (%v)\n", err)
			} else {
				fmt.Fprintln(out, "Shell on this device: working")
			}
			fmt.Fprintf(out, "Files for Chat on this device: %s\n", box.Root())
		} else {
			fmt.Fprintf(out, "Raygent is not set up on this device yet (%v)\n", err)
		}
	}
	fmt.Fprintln(out)
	if app != nil {
		v, err := app.SolView(ctx)
		if err == nil {
			fmt.Fprintln(out, v.Report())
			return nil
		}
		fmt.Fprintf(out, "Sol through the app: %v\n", err)
	}
	link := SolLink(ctx, g.paths)
	if link == nil {
		fmt.Fprintln(out, "Sol: not connected. Either Sol is not running on this device or it has no sol command. Chats still work without it, with no apps, devices or people.")
		return nil
	}
	v, err := remote.LookAtSol(ctx, link)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, v.Report())
	return nil
}
