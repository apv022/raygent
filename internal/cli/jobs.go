package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/localcli"
)

func cmdJobs(ctx context.Context, args []string, env Env) error {
	bad := errors.New("use jobs list, jobs emit ID or jobs dry ID with a JSON event on stdin")
	q := jobs.Request{Op: "list"}
	switch {
	case len(args) == 1 && args[0] == "list":
	case len(args) == 2 && (args[0] == "emit" || args[0] == "dry"):
		// Decode only the event. Never trust an outbox wrapper to select the
		// operation, prompt, destination or policy. Ignore unrelated metadata.
		var b struct{ Event *jobs.Event }
		raw, e := io.ReadAll(io.LimitReader(env.Stdin, 8193))
		if e != nil || len(raw) > 8192 || json.Unmarshal(raw, &b) != nil || b.Event == nil {
			return bad
		}
		q.Op, q.ID, q.Event = args[0], args[1], b.Event
	default:
		return bad
	}
	c, _, e := localcli.Connect(ctx)
	if e != nil {
		return e
	}
	if c == nil {
		return jobs.ErrUnavailable
	}
	v, e := c.Jobs(ctx, q)
	if e != nil {
		return e
	}
	if q.Op == "list" {
		for i := range v.Jobs {
			v.Jobs[i].Prompt = ""

		}
	}
	return json.NewEncoder(env.Stdout).Encode(v)
}

// cmdSchedules shows and controls the schedules of the running app from the terminal.
func cmdSchedules(ctx context.Context, args []string, env Env) error {
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	act := jobs.Action{Op: "list"}
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "list":
	case len(args) == 2 && slices.Contains([]string{"history", "pause", "resume", "run", "cancel", "place", "delete"}, args[0]):
		act.Op, act.ID = args[0], args[1]
	default:
		return errors.New("use schedules, or schedules history|pause|resume|run|cancel|place|delete ID")
	}
	c, _, err := localcli.Connect(ctx)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("the Raygent app is not running here, and schedules run inside it")
	}
	out, err := c.Automations(ctx, act)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(env.Stdout).Encode(out)
	}
	if out.Note != "" {
		fmt.Fprintln(env.Stdout, out.Note)
	}
	if act.Op == "list" && len(out.Automations) == 0 {
		fmt.Fprintln(env.Stdout, "Nothing is scheduled.")
	}
	stamp := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Local().Format("Mon 2 Jan 15:04")
	}
	w := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	for _, j := range out.Automations {
		state := j.State
		if j.Reason != "" {
			state += " (" + j.Reason + ")"
		}
		place := ""
		if j.Kind == "work" && j.Location != "" {
			place = core.LocationLabels[core.Location(j.Location)] + " · " + core.AccessLabels[core.AccessMode(j.Access)]
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", j.ID, state, j.Kind, j.Title, j.Trigger.Label, place, stamp(j.Next))
	}
	for _, r := range out.Runs {
		at := r.Started
		if at == nil {
			at = r.Due
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\n", stamp(at), r.Status, r.Why)
	}
	return w.Flush()
}
