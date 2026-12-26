package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

// FollowUps is installed only by the scheduler-owning runner. No client or
// model argument can select an owner, runner, session, grant or mount.
type FollowUps struct {
	Manager *jobs.Manager
	Host    jobs.Runner
}
type followUpTool struct {
	s    *session
	task *task
}

// Offer this per turn so pre-upgrade conversations work without rewriting
// their stored tools. No delegate, scheduled turn or dispatched child can arm one.
func (s *session) followUpToolLocked(t *task) tools.Tool {
	i := s.info
	if s.a.followUps == nil || s.task != t || i.Origin != OriginClient || i.Parent != "" || i.ChatParent != "" || i.Archived || s.deleting || i.Mode != ModeChat && i.Project == "" {
		return nil
	}
	if t.job != nil && !t.job.check {
		return nil
	}
	return followUpTool{s, t}
}
func (s *session) callTool(t *task, name string) tools.Tool {
	if name == "current_time" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.hasClock(t) {
			return clockTool{s.a.now}
		}
		return nil
	}
	if name == "offer" || name == keepSkill {
		s.mu.Lock()
		defer s.mu.Unlock()
		if name == keepSkill {
			return s.keepToolLocked()
		}
		return s.offerToolLocked(t)
	}
	if name != "follow_up" && name != "wait_for_next_check" {
		if t := s.tool(name); t != nil {
			return t
		}
		s.tmu.RLock()
		offered := len(s.defs) > 0
		s.tmu.RUnlock()
		if offered {
			for _, x := range s.engineTools() {
				if x.Def().Name == name {
					return x
				}
			}
		}
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	extra := s.followUpToolLocked(t)
	if extra != nil && extra.Def().Name == name {
		return extra
	}
	return nil
}
func (f followUpTool) Def() llm.Tool {
	if f.task.job != nil {
		return llm.Tool{Name: "wait_for_next_check", Description: "Only when the condition is still unmet. End this check quietly. Call alone. Otherwise answer normally to report and stop.", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}
	}
	return llm.Tool{Name: "follow_up", Description: "Only on explicit current owner direction. Same-chat jobs. Create a completion hook BEFORE launching a background shell script, or set a reminder, schedule or conditional check. Owner reviews once. List to find IDs for update, pause or delete. Never ask for IDs or use Raychat. Do not include secrets. Updates replace the timer and authorize a fresh total.",
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
 "action":{"type":"string","enum":["create","list","update","pause","delete"]},
 "id":{"type":"string","description":"From list, only when modifying a job"},
 "trigger":{"type":"string","description":"completion for a single script, timer for a delay, at for a future RFC3339 timestamp, repeat for cron or interval, check to repeat until condition met"},
 "when":{"type":"string","description":"Empty for completion. Otherwise 15m, 2h, RFC3339 timestamp or five-field cron"},
 "zone":{"type":"string","description":"IANA timezone, defaults to the conversation zone"},
 "prompt":{"type":"string","description":"Fixed instructions including condition and what to report here"},
 "runs":{"type":"integer","description":"Lifetime maximum starts, 1 to 24, default 1. Use only the requested number."}
 },"required":["action"]}`)}
}

func (f followUpTool) Prepare(ts *tools.Session, args string) (*tools.Prepared, error) {
	type request struct {
		Action, ID, Trigger, When, Zone, Prompt string
		Runs                                    int
	}
	var in request
	dec := json.NewDecoder(strings.NewReader(args))
	dec.DisallowUnknownFields()
	if len(args) > 16384 || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid follow-up fields")
	}
	p := &tools.Prepared{NoRule: "runner-local schedule control, no tool grants", Effect: tools.EffectRead}
	if f.task.job != nil {
		if in != (request{}) {
			return nil, jobs.ErrUnavailable
		}
		p.Run = func(context.Context) tools.Result {
			f.s.mu.Lock()
			f.task.job.waiting = true
			f.s.mu.Unlock()
			return tools.Result{Output: jobs.Waiting}
		}
		return p, nil
	}
	svc := f.s.a.followUps
	q := jobs.Request{Session: ts.ID, Prompt: strings.TrimSpace(in.Prompt), When: in.When, Zone: in.Zone, ID: in.ID}
	if in.Action == "create" || in.Action == "update" {
		if q.Prompt == "" || len(q.Prompt) > 4096 || (q.ID == "") != (in.Action == "create") {
			return nil, errors.New("give fixed instructions, and an existing id only for update")
		}
	} else {
		q.Prompt = ""
	}
	target, e := svc.Host.Inspect(ts.ID, q.Prompt)
	if e != nil {
		return nil, e
	}
	if in.Action != "create" {
		v, e := svc.Manager.Change(jobs.Request{Session: ts.ID, Op: "list"}, target.Owner, target.Device, svc.Host, time.Now())
		if e != nil {
			return nil, e
		}
		if in.Action == "list" {
			p.Run = func(context.Context) tools.Result {
				for i := range v.Jobs {
					j := &v.Jobs[i]
					j.Target = jobs.Target{}
					j.Revision = ""
					if len(j.History) > 1 {
						j.History = j.History[:1]
					}
				}
				b, _ := json.Marshal(v.Jobs)
				return tools.Result{Output: string(b)}
			}
			return p, nil
		}
		for _, j := range v.Jobs {
			if j.ID == in.ID {
				q.Revision = j.Revision
				if in.Action == "pause" || in.Action == "delete" {
					p.ConfirmOnce = fmt.Sprintf("%s this conversation’s job on %s? %s %s %s\n%q", in.Action, target.Node, j.Kind, j.When, j.Zone, j.Prompt)
					p.Run = func(ctx context.Context) tools.Result {
						if ctx.Err() != nil || svc.Manager.Stop(target, j.ID, j.Revision, in.Action == "delete", time.Now()) != nil {
							return tools.Result{IsError: true, Output: "No change. Check the latest status and pause running jobs before deletion."}
						}
						return tools.Result{Output: "Schedule " + in.Action + " confirmed. Any independent shell process is separate."}
					}
					return p, nil
				}
			}
		}
		if q.Revision == "" || in.Action != "update" {
			return nil, jobs.ErrUnavailable
		}
	}
	if q.Zone == "" {
		f.s.mu.Lock()
		q.Zone = f.s.zone
		f.s.mu.Unlock()
		if q.Zone == "" {
			q.Zone = "UTC"
		}
	}
	if in.Runs == 0 {
		in.Runs = 1
	}
	if in.Runs < 1 || in.Runs > 24 {
		return nil, errors.New("choose 1–24 total starts")
	}
	q.Limit = in.Runs
	root, mount := "", ""
	var delay time.Duration
	switch in.Trigger {
	case "completion":
		if q.When != "" || in.Runs != 1 || q.ID != "" {
			return nil, errors.New("create completion with no time and one start")
		}
		q.Kind = "completion"
		root, mount = target.Project, "/work"
		f.s.mu.Lock()
		level := f.s.info.ProjectAccess
		f.s.mu.Unlock()
		if root == "" && f.s.a.access != nil {
			level, _ = f.s.a.accessMode()
		}
		if level == AccessOff {
			return nil, errors.New("completion needs the current workbox access, which is off")
		}
		if root == "" {
			box, ok := f.s.a.toolCfg.Runner.(*runner.Podman)
			if !ok || box.Layout == nil || f.s.tool("shell") == nil && f.s.tool("run") == nil {
				return nil, errors.New("Chat requires the run grant to signal completion")
			}
			root, mount = box.Layout.Scratch, "/scratch"
		}
	case "timer":
		delay, e = time.ParseDuration(q.When)
		if e != nil || delay < time.Second || in.Runs != 1 {
			return nil, errors.New("timer needs one duration such as 15m")
		}
	case "at":
		stamp, e := time.Parse(time.RFC3339, q.When)
		if e != nil || !stamp.After(time.Now()) || in.Runs != 1 {
			return nil, errors.New("use one future RFC3339 instant")
		}
	case "repeat", "check":
		if _, err := time.Parse(time.RFC3339, q.When); err == nil || q.When == "" {
			return nil, errors.New("give a cron expression or interval")
		}
	default:
		return nil, errors.New("choose completion, timer, at, repeat or check")
	}
	trigger := fmt.Sprintf("%s %q (%s)", in.Trigger, q.When, q.Zone)
	if in.Trigger == "completion" {
		trigger = "one completion signal within 48 hours"
	}
	p.ConfirmOnce = fmt.Sprintf("Activate %s here on %s? Up to %d total starts using %s and current conversation tools, including shell where enabled. History and tool results may reach the provider and incur charges.\nInstructions: %q", trigger, target.Node, in.Runs, target.Model, q.Prompt)
	if in.Action == "update" {
		p.ConfirmOnce = "Replace the previous timer and reset its total. " + p.ConfirmOnce
	}
	p.Run = func(ctx context.Context) tools.Result {
		if ctx.Err() != nil {
			return tools.Result{IsError: true, Output: "Cancelled"}
		}
		now := time.Now()
		if delay > 0 {
			q.When = now.Add(delay).Format(time.RFC3339Nano)
		}
		name, e := svc.Manager.Activate(svc.Host, target, q, in.Runs, in.Trigger == "check", root, now)
		if e != nil {
			return tools.Result{IsError: true, Output: "Not activated: " + e.Error()}
		}
		if name == "" {
			return tools.Result{Output: "Enabled for this conversation. No other scheduling needed."}
		}
		base := mount + "/" + name
		return tools.Result{Output: fmt.Sprintf("One completion armed for 48h. A command you start in the background with shell wakes this chat by itself and needs none of this. For anything else, substitute your foreground command and log path: nohup sh -c 'if COMMAND; then touch %s.ok; else touch %s.failed; fi' </dev/null >LOG 2>&1 & echo $!\nFor an existing process, signal from a bounded watcher of its actual exit status. Do not signal on launch. End this turn after verifying launch. The signal triggers a new turn here. Verify output in that turn.", base, base)}
	}
	return p, nil
}
