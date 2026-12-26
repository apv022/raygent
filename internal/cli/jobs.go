package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"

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
