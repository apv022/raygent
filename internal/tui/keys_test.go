package tui

import (
	"context"
	"github.com/apv022/raygent/internal/core"
	"strings"
	"testing"
)

type cancelRecorder struct {
	core.Core
	count int
}

func (c *cancelRecorder) Cancel(context.Context, core.SessionID) error { c.count++; return nil }
func TestKeys(t *testing.T) {
	c := &cancelRecorder{}
	u := ui{c: c, ctx: t.Context(), state: core.StateRunning, input: []rune("draft"), cursor: 5, o: Options{Node: "Lab"}}
	ctrl := key{kind: kCtrlC}
	if u.key(ctrl) || c.count != 1 || string(u.input) != "draft" {
		t.Fatal("interrupt lost draft")
	}
	u.state = core.StateIdle
	if u.key(ctrl) || len(u.input) != 0 || u.key(ctrl) || !u.key(ctrl) {
		t.Fatal("quit sequence")
	}
	u.input = []rune("/res")
	u.key(key{kind: kTab})
	if string(u.input) != "/resume" {
		t.Fatal("completion")
	}
	u.key(key{kind: kEsc})
	if len(u.input) != 0 {
		t.Fatal("escape")
	}
	if slashHints("/res") != "/resume" || !u.command("/status") || !strings.Contains(u.blocks[0].text, "Lab") {
		t.Fatal("status")
	}
}

type chatRecorder struct{ core.Core }

func (chatRecorder) ChatControl(_ context.Context, id core.SessionID, op, name string) (core.ChatResult, error) {
	return core.ChatResult{Current: name, Notice: string(id) + "/" + op}, nil
}

func TestSlashControls(t *testing.T) {
	u := ui{c: chatRecorder{}, ctx: t.Context(), cur: "original", models: make(chan controlReply, 1)}
	for _, c := range []struct {
		cmd, notice, name string
		picker            bool
	}{{"/model", "original/model", "", true}, {"/model small", "original/model", "small", false}, {"/compress", "original/compress", "", false}} {
		u.send(c.cmd)
		r := <-u.models
		if r.err != nil || r.id != "original" || r.picker != c.picker || r.out.Notice != c.notice || r.out.Current != c.name {
			t.Fatal(r)
		}
	}
}
