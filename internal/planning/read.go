package planning

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

var denied = errors.New("a planning read was not authorized or returned invalid data")

// Read never invokes a model or an owner CLI. Only currently advertised,
// approval-free read actions may run with the app's existing Sol identity.
func Read(ctx context.Context, api sol.API, day time.Time, allow func(string) bool) (Counts, error) {
	var counts Counts
	specs, e := api.Actions(ctx, "")
	if e != nil {
		return counts, ErrUnavailable
	}
	read := func(name string, args map[string]string, result any) error {
		ok := false
		for _, s := range specs {
			if s.Name == name {
				if ok || s.Effect != sol.EffectRead || s.OutputSecret || s.Approval != "" && s.Approval != sol.ApprovalNever {
					return denied
				}
				ok = true
			}
		}
		if !ok || !allow(name) || ctx.Err() != nil {
			return denied
		}
		b, _ := json.Marshal(args)
		r, e := api.CallAction(ctx, sol.ActionCall{Action: name, Args: b})
		if e != nil {
			var apiErr *sol.Error
			if errors.As(e, &apiErr) && !errors.Is(e, sol.ErrUnavailable) {
				return denied
			}
			return ErrUnavailable
		}
		if r.Approval != "" || len(r.Output) > 1<<20 || json.Unmarshal(r.Output, result) != nil {
			return denied
		}
		return nil
	}
	// tasks.today follows the host timezone. Compare scheduled due dates to
	// the chosen civil day instead, even when it differs from the host's day.
	var tasks struct {
		Tasks *[]struct {
			Due  string
			Done bool
		}
	}
	if e := read("tasks.list", map[string]string{"smart": "scheduled"}, &tasks); e != nil {
		return Counts{}, e
	}
	if tasks.Tasks == nil {
		return Counts{}, denied
	}
	today := day.Format(time.DateOnly)
	for _, t := range *tasks.Tasks {
		if t.Done {
			continue
		}
		if _, e := time.Parse(time.DateOnly, t.Due); e != nil {
			return Counts{}, denied
		}
		switch strings.Compare(t.Due, today) {
		case -1:
			counts.Overdue++
		case 0:
			counts.Due++
		}
	}
	var agenda struct{ Occurrences *[]struct{} }
	args := map[string]string{"from": today, "to": day.AddDate(0, 0, 1).Format(time.DateOnly), "zone": day.Location().String()}
	if e := read("calendar.agenda", args, &agenda); e != nil {
		return Counts{}, e
	}
	if agenda.Occurrences == nil {
		return Counts{}, denied
	}
	counts.Events = len(*agenda.Occurrences)
	return counts, nil
}
