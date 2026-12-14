package coding

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	var starts atomic.Int32
	ready := make(chan struct{}, 2)
	run := func(ctx context.Context, j Job, prompt string, emit func(string, string, string)) error {
		starts.Add(1)
		emit("native-123", "first line", "")
		ready <- struct{}{}
		if j.Native == "" {
			<-ctx.Done()
			return ctx.Err()
		}
		if j.Native != "native-123" {
			return errors.New("lost id")
		}
		emit("", "review", "blocked")
		return nil
	}
	m := Open(dir, run)
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	q := Request{Token: "token-001", Runner: "codex", Project: "repo", Op: "start", Prompt: "fixture"}
	send := func(q Request) View {
		t.Helper()
		v, e := m.Coding(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	v := send(q)
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	send(q)
	if starts.Load() != 1 {
		t.Fatal("duplicate")
	}
	q.Token = "token-002"
	if _, e := m.Coding(ctx, q); e == nil {
		t.Fatal("second writer")
	}
	read := Request{Op: "watch", ID: v.Detail.ID}
	v = send(read)
	if v.Detail.Output != "first line\n" || v.Detail.State != "active" {
		t.Fatal(v)
	}
	away, leave := context.WithCancel(ctx)
	leave()
	read.After = v.Version
	if _, e := m.Coding(away, read); e == nil {
		t.Fatal("watch not detached")
	}
	send(Request{ID: read.ID, Op: "stop"})
	wait := func(state string) {
		for v.Detail.State != state {
			read.After = v.Version
			v = send(read)
		}
	}
	wait("stopped")
	m = Open(dir, run)
	defer m.Close()
	q.Op = "resume"
	q.ID = read.ID
	v = send(q)
	wait("approval needed")
	if starts.Load() != 2 || v.Detail.Native != "native-123" {
		t.Fatal(v)
	}
	m = Open(dir, run)
	send(q)
	if starts.Load() != 2 {
		t.Fatal("replayed after reconnect")
	}
}

func TestNativeProtocol(t *testing.T) {
	var id, text, state string
	emit := func(i, s, k string) { id += i; text += s; state += k }
	for _, line := range []string{
		`{"type":"thread.started","thread_id":"codex-123"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"ready"}}`,
		`{"type":"system","session_id":"claude-123"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"},{"type":"tool_use","text":"ignore"}]}}`,
		`{"type":"result","permission_denials":[{}],"usage":{"tokens":777}}`,
	} {
		if !consume([]byte(line), emit) {
			t.Fatal("bad event")
		}
	}
	if id != "codex-123claude-123" || text != "readydoneReview permissions in the native runner before resuming." || state != "blocked" {
		t.Fatal(id, text, state)
	}
}
