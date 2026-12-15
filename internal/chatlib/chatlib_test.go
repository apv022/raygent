package chatlib

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

func startChat(t *testing.T, c *fakecore.Core, prompt string) core.SessionInfo {
	t.Helper()
	info, err := c.Start(context.Background(), core.NewSession{Prompt: prompt, Mode: core.ModeChat, Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(context.Background(), info.ID); err != nil {
		t.Fatal(err)
	}
	return info
}

func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			out[rel] = string(b)
		}
		return nil
	})
	return out
}

// Two cores (a laptop and a desktop) share one synced folder. Both migrate their existing chats
// at once and again: one copy of everything, the originals untouched, and a third device that
// runs nothing reads the same history.
func TestTwoCoresOneFolderNoDuplicates(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	laptop := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	desktop := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	a := startChat(t, laptop, "plan the trip")
	b := startChat(t, desktop, "compare phones")
	if err := laptop.Prompt(ctx, a.ID, "and the budget"); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Wait(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	la, _ := Open(root, "laptop")
	lb, _ := Open(root, "desktop")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ { // concurrent, repeated exports from both
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := la.Migrate(ctx, laptop); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := lb.Migrate(ctx, desktop); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	before := files(t, root)

	phone, _ := Open(root, "phone") // reads only
	chats, err := phone.Chats()
	if err != nil || len(chats) != 2 {
		t.Fatalf("chats: %v %v", chats, err)
	}
	msgs, err := phone.Messages(ChatID(a.ID))
	if err != nil {
		t.Fatal(err)
	}
	var users, replies int
	ids := map[string]bool{}
	for _, m := range msgs {
		if ids[m.ID] {
			t.Fatalf("duplicate %s", m.ID)
		}
		ids[m.ID] = true
		switch m.Kind {
		case KindUser:
			users++
		case KindAssistant:
			replies++
		}
	}
	if users != 2 || replies != 2 || msgs[0].Text != "plan the trip" || msgs[0].Kind != KindUser {
		t.Fatalf("laptop chat: %d users %d replies, %+v", users, replies, msgs)
	}
	if m, _ := phone.Messages(ChatID(b.ID)); len(m) != 2 {
		t.Fatalf("desktop chat has %d messages", len(m))
	}

	// Exporting again changes nothing on disk (no new files, no rewrites).
	if _, err := la.Migrate(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if after := files(t, root); len(after) != len(before) {
		t.Fatalf("a repeat export changed the folder: %d -> %d files", len(before), len(after))
	}
	// The originals are still there: the core still lists its sessions.
	if list, _ := laptop.Sessions(ctx); len(list) != 1 {
		t.Fatal("the core lost a session")
	}
}

// merge copies files that the other side has and this one lacks, the way a file syncer does
// after being offline. A path both sides have keeps this side's bytes.
func merge(t *testing.T, from, to, owner string) {
	t.Helper()
	for rel, content := range files(t, from) {
		dst := filepath.Join(to, rel)
		// Each device is the only writer of its own meta file, so its newest copy replaces older ones.
		if _, err := os.Stat(dst); err == nil && !strings.HasSuffix(rel, "meta."+owner+".json") {
			continue
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Both devices work offline on the same chat, then reconnect: the union with no loss or
// duplicate, and the newest title wins everywhere.
func TestOfflineEditsMergeWithoutLoss(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	a, _ := Open(rootA, "laptop")
	b, _ := Open(rootB, "desktop")
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	chat := "chat-1"
	first := Message{ID: ID("laptop", chat, 1), Chat: chat, Kind: KindUser, Text: "hello", Time: t0, Device: "laptop", Seq: 1}
	for _, l := range []*Lib{a, b} { // the state both saw before going offline
		if _, err := l.Append(first); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.SetMeta(Meta{Chat: chat, Title: "Hello", Created: t0, Updated: t0}); err != nil {
		t.Fatal(err)
	}
	merge(t, rootA, rootB, "laptop")
	// Offline: the laptop answers; the desktop renames and adds an unrelated reply of its own.
	if _, err := a.Append(Message{ID: ID("laptop", chat, 2), Chat: chat, Kind: KindAssistant, Text: "hi", Time: t0.Add(time.Second), Device: "laptop", Seq: 2}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetMeta(Meta{Chat: chat, Title: "Greeting", Created: t0, Updated: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Append(Message{ID: ID("desktop", chat, 1), Chat: chat, Kind: KindUser, Text: "another turn", Time: t0.Add(2 * time.Second), Device: "desktop", Seq: 1}); err != nil {
		t.Fatal(err)
	}
	// Reconnect, both directions, twice.
	for i := 0; i < 2; i++ {
		merge(t, rootA, rootB, "laptop")
		merge(t, rootB, rootA, "desktop")
	}
	for name, l := range map[string]*Lib{"laptop": a, "desktop": b} {
		msgs, _ := l.Messages(chat)
		if len(msgs) != 3 || msgs[0].Text != "hello" || msgs[1].Text != "hi" || msgs[2].Text != "another turn" {
			t.Fatalf("%s sees %+v", name, msgs)
		}
		cs, _ := l.Chats()
		if len(cs) != 1 || cs[0].Title != "Greeting" || !cs[0].Created.Equal(t0) {
			t.Fatalf("%s meta %+v", name, cs)
		}
	}
	// Deleting is a newer meta, and wins on both.
	if err := a.SetMeta(Meta{Chat: chat, Title: "Greeting", Created: t0, Updated: t0.Add(time.Hour), Deleted: true}); err != nil {
		t.Fatal(err)
	}
	merge(t, rootA, rootB, "laptop")
	if cs, _ := b.Chats(); len(cs) != 0 {
		t.Fatalf("deleted chat still listed: %+v", cs)
	}
}

// What must never reach the shared folder, and what must never be read from it.
func TestNoSecretsNoToolOutputAndStrictNames(t *testing.T) {
	root := t.TempDir()
	l, _ := Open(root, "laptop")
	info := core.SessionInfo{ID: "s-1", Title: "t", Owner: "laptop", Created: time.Now(), Updated: time.Now()}
	now := time.Now()
	evs := []core.Event{
		{Seq: 1, Time: now, Type: core.EvUser, Text: "run it"},
		{Seq: 2, Time: now, Type: core.EvToolStart, Call: &core.ToolCallInfo{ID: "c", Tool: "shell", Arguments: `{"cmd":"echo sk-SECRETKEY"}`}},
		{Seq: 3, Time: now, Type: core.EvToolResult, Result: &core.ToolResult{Output: "token=sk-SECRETKEY"}},
		{Seq: 4, Time: now, Type: core.EvConfirm, Confirm: &core.ConfirmInfo{ID: "grant-1"}},
		{Seq: 5, Time: now, Type: core.EvReasoning, Text: "private thoughts"},
		{Seq: 6, Time: now, Type: core.EvText, Text: "Done."},
		{Seq: 7, Time: now, Type: core.EvDone, Text: "Done."},
	}
	if err := l.Export(info, evs); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files(t, root) {
		for _, bad := range []string{"SECRETKEY", "private thoughts", "grant-1", "shell"} {
			if strings.Contains(content, bad) {
				t.Fatalf("%s contains %q", rel, bad)
			}
		}
	}
	// Stray and conflict files, and a path-like chat id, are ignored or refused.
	_ = os.WriteFile(filepath.Join(root, "s-1", "m", "abc (conflict from phone 2026-12-13).json"), []byte(`{"id":"x"}`), 0o600)
	_ = os.WriteFile(filepath.Join(root, "s-1", "meta.phone (conflict).json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(root, "s-1", "m", strings.Repeat("0", 24)+".json"), []byte(`not json`), 0o600)
	if m, _ := l.Messages("s-1"); len(m) != 2 {
		t.Fatalf("messages: %+v", m)
	}
	if _, err := l.Messages("../etc"); err == nil {
		t.Fatal("a path was accepted as a chat id")
	}
	if _, err := l.Append(Message{ID: "../../x", Chat: "s-1", Kind: KindUser}); err == nil {
		t.Fatal("a path was accepted as a message id")
	}
	if _, err := Open(root, "../evil"); err == nil {
		t.Fatal("a path was accepted as a device")
	}
	// Reading never starts anything: the library has no execution state at all.
	for rel := range files(t, root) {
		if strings.Contains(rel, "lease") || strings.Contains(rel, "job") || strings.Contains(rel, "token") {
			t.Fatalf("unexpected file %s", rel)
		}
	}
}

func TestDeletionSurvivesOfflineExport(t *testing.T) {
	root := t.TempDir()
	a, _ := Open(root, "a")
	b, _ := Open(root, "b")
	for _, m := range []Meta{{Chat: "keep"}, {Chat: "gone"}, {Chat: "gone", Deleted: true}} {
		if err := a.SetMeta(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetMeta(Meta{Chat: "gone", Updated: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	reopened, _ := Open(root, "a")
	if rows, err := reopened.Chats(); err != nil || len(rows) != 1 || rows[0].Chat != "keep" {
		t.Fatal("library resurrected deleted chat")
	}
}
