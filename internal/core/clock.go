package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

type zoneKey struct{}

var zoneName = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_+/-]{0,79}$")

func validZone(name string) bool {
	if !zoneName.MatchString(name) || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// WithZone carries only the owner's display zone. The instant comes from the runner.
func WithZone(ctx context.Context, name string) context.Context {
	if !validZone(name) {
		return ctx
	}
	return context.WithValue(ctx, zoneKey{}, name)
}
func Zone(ctx context.Context) string { v, _ := ctx.Value(zoneKey{}).(string); return v }

// runnerZone is this machine's IANA zone, "" when it cannot be told.
var runnerZone = sync.OnceValue(func() string {
	if z := os.Getenv("TZ"); validZone(z) {
		return z
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if _, z, ok := strings.Cut(p, "zoneinfo/"); ok && validZone(z) {
			return z
		}
	}
	return ""
})

func clockText(now time.Time, zone string) string {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" {
		loc = time.UTC
		zone = "UTC (client zone unknown, ask if needed)"
	}
	local := now.In(loc)
	return fmt.Sprintf("%s %s. UTC %s. Yesterday %s, today %s, tomorrow %s.", zone, local.Format("Monday 2006-01-02 15:04:05 -07:00"), now.UTC().Format(time.RFC3339), local.AddDate(0, 0, -1).Format(time.DateOnly), local.Format(time.DateOnly), local.AddDate(0, 0, 1).Format(time.DateOnly))
}
func (s *session) turnZone(t *task) string {
	if t != nil && t.job != nil && t.job.zone != "" {
		return t.job.zone
	}
	return s.zone
}

func (s *session) hasClock(t *task) bool {
	return s.info.ChatParent == "" && (s.turnZone(t) != "" || s.info.Mode == ModeChat && s.a.followUps != nil)
}

type clockTool struct{ now func() time.Time }

func (c clockTool) Def() llm.Tool {
	return llm.Tool{Name: "current_time", Description: "Convert the trusted current time to an IANA time zone locally, without a web request.", Parameters: json.RawMessage(`{"type":"object","properties":{"zone":{"type":"string","description":"IANA timezone such as Europe/Moscow"}},"required":["zone"]}`)}
}
func (c clockTool) Prepare(_ *tools.Session, args string) (*tools.Prepared, error) {
	var in struct{ Zone string }
	if json.Unmarshal([]byte(args), &in) != nil || !validZone(in.Zone) {
		return nil, errors.New("use a valid IANA time zone")
	}
	return &tools.Prepared{Effect: tools.EffectRead, NoRule: "local clock calculation", Run: func(context.Context) tools.Result { return tools.Result{Output: clockText(c.now(), in.Zone)} }}, nil
}
