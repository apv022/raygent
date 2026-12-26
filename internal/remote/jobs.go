package remote

import (
	"context"
	"encoding/json"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/sol/sdk/go/sol"
)

func (c *Client) Jobs(ctx context.Context, q jobs.Request) (jobs.View, error) {
	var v jobs.View
	err := c.call(ctx, request{M: "jobs", Jobs: &q}, &v)
	return v, err
}
func jobRequest(ctx context.Context, c any, caller sol.Caller, local bool, q *jobs.Request) answer {
	var out jobs.View
	err := jobs.ErrUnavailable
	if q != nil {
		if local {
			if h, ok := c.(interface {
				LocalJobs(context.Context, jobs.Request) (jobs.View, error)
			}); ok && q.Device == "" {
				out, err = h.LocalJobs(ctx, *q)
			}
		} else if h, ok := c.(interface {
			ReceiveJobs(context.Context, sol.Caller, jobs.Request) (jobs.View, error)
		}); ok && q.Device != "" && q.Event == nil && q.Op != "emit" && q.Op != "dry" {
			out, err = h.ReceiveJobs(ctx, caller, *q)
		}
	}
	if err != nil {
		return answer{E: err.Error()}
	}
	b, _ := json.Marshal(out)
	return answer{R: b}
}
