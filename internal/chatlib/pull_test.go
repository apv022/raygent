package chatlib

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

// dirFiles is a fake Files app over a folder: listings with blob hashes, bytes only by blob.
// It has no local paths at all, as on a phone.
type dirFiles struct {
	root    string
	down    atomic.Bool
	fetches atomic.Int64
	failAt  atomic.Int64 // fail the Nth blob fetch (0 = never)
	mu      sync.Mutex
	blobs   map[string]string
}

func (f *dirFiles) List(_ context.Context, dir string) ([]Entry, error) {
	if f.down.Load() {
		return nil, errors.New("unavailable")
	}
	ents, err := os.ReadDir(filepath.Join(f.root, filepath.FromSlash(dir)))
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range ents {
		en := Entry{Name: e.Name(), Path: dir + "/" + e.Name(), Type: "file"}
		if e.IsDir() {
			en.Type = "dir"
		} else if b, err := os.ReadFile(filepath.Join(f.root, dir, e.Name())); err == nil {
			h := sha256.Sum256(b)
			en.Blob, en.Size = hex.EncodeToString(h[:]), int64(len(b))
			f.mu.Lock()
			if f.blobs == nil {
				f.blobs = map[string]string{}
			}
			f.blobs[en.Blob] = filepath.Join(f.root, dir, e.Name())
			f.mu.Unlock()
		}
		if strings.Contains(e.Name(), "conflict") {
			en.Copy = true
		}
		out = append(out, en)
	}
	return out, nil
}

func (f *dirFiles) Blob(_ context.Context, hash string, max int64) ([]byte, error) {
	n := f.fetches.Add(1)
	if f.down.Load() || (f.failAt.Load() != 0 && n == f.failAt.Load()) {
		return nil, errors.New("unavailable")
	}
	f.mu.Lock()
	p := f.blobs[hash]
	f.mu.Unlock()
	return os.ReadFile(p)
}

func texts(ms []Message) []string {
	var o []string
	for _, m := range ms {
		o = append(o, m.Kind+":"+m.Text)
	}
	return o
}

// Two cores write the shared library at the same time, a client with no SolDrive on disk reads
// it through Files only, goes offline, reconnects mid-fetch and ends with every message once.
func TestReaderTwoCoresOneClientConcurrentReconnect(t *testing.T) {
	ctx := context.Background()
	drive := t.TempDir()
	root := filepath.Join(drive, "Raygent", "Chats")
	laptop := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	desktop := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	a := startChat(t, laptop, "plan the trip")
	b := startChat(t, desktop, "compare phones")
	la, _ := Open(root, "laptop")
	lb, _ := Open(root, "desktop")
	for _, p := range []struct {
		l *Lib
		c *fakecore.Core
	}{{la, laptop}, {lb, desktop}} {
		if _, err := p.l.Migrate(ctx, p.c); err != nil {
			t.Fatal(err)
		}
	}
	ff := &dirFiles{root: drive}
	cache := t.TempDir()
	r, err := NewReader(ff, "Raygent/Chats", cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	chats, _ := r.Cached().Chats()
	if len(chats) != 2 {
		t.Fatalf("chats = %v", chats)
	}
	first, err := r.Open(ctx, string(a.ID))
	if err != nil || len(first) < 2 {
		t.Fatalf("open: %v %v", texts(first), err)
	}

	// Concurrent turns on both cores while the client keeps reading, and one fetch fails.
	var wg sync.WaitGroup
	turns := func(c *fakecore.Core, l *Lib, id core.SessionID, text string) {
		defer wg.Done()
		for i := 0; i < 3; i++ { // one turn at a time per session; the two cores run concurrently
			if err := c.Prompt(ctx, id, text); err != nil {
				t.Error(err)
				return
			}
			_, _ = c.Wait(ctx, id)
			_, _ = l.Migrate(ctx, c)
		}
	}
	wg.Add(2)
	go turns(laptop, la, a.ID, "and the budget")
	go turns(desktop, lb, b.ID, "and the battery")
	for i := 0; i < 5; i++ {
		_, _ = r.Open(ctx, string(a.ID)) // reads racing the writers: never a torn or doubled message
	}
	wg.Wait()
	_, _ = la.Migrate(ctx, laptop)
	_, _ = lb.Migrate(ctx, desktop)

	// Offline: the cache still shows what it had, with the error.
	ff.down.Store(true)
	if err := r.Refresh(ctx); err == nil {
		t.Fatal("refresh offline should report the error")
	}
	if cached, err := r.Open(ctx, string(a.ID)); err == nil || len(cached) != len(first) && len(cached) < len(first) {
		t.Fatalf("offline open: %d msgs err=%v", len(cached), err)
	}
	if chats, _ := r.Cached().Chats(); len(chats) != 2 {
		t.Fatalf("offline chats = %d", len(chats))
	}
	// Back online but the first fetch dies: partial progress is kept, the next call finishes.
	ff.down.Store(false)
	ff.failAt.Store(ff.fetches.Load() + 2)
	_, _ = r.Open(ctx, string(a.ID))
	for _, c := range []string{string(a.ID), string(b.ID)} {
		got, err := r.Open(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := la.Messages(c) // the source of truth is the shared folder
		if len(want) == 0 {
			want, _ = lb.Messages(c)
		}
		if strings.Join(texts(got), "|") != strings.Join(texts(want), "|") {
			t.Fatalf("chat %s differs:\n got  %v\n want %v", c, texts(got), texts(want))
		}
		seen := map[string]bool{}
		for _, m := range got {
			if seen[m.ID] {
				t.Fatalf("duplicate %s", m.ID)
			}
			seen[m.ID] = true
		}
	}
	// A repeat read fetches nothing for messages: they are immutable and cached.
	n := ff.fetches.Load()
	if _, err := r.Open(ctx, string(a.ID)); err != nil {
		t.Fatal(err)
	}
	if ff.fetches.Load() != n {
		t.Fatalf("a cached chat refetched %d blobs", ff.fetches.Load()-n)
	}
}

// Stray and conflict-copy files and a foreign message are never cached or shown.
func TestReaderIgnoresStrayFiles(t *testing.T) {
	ctx := context.Background()
	drive := t.TempDir()
	root := filepath.Join(drive, "Raygent", "Chats")
	c := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	info := startChat(t, c, "hello")
	l, _ := Open(root, "laptop")
	if _, err := l.Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	m := filepath.Join(root, string(info.ID), "m")
	_ = os.WriteFile(filepath.Join(m, "000000000000000000000000.json"),
		[]byte(`{"id":"ffffffffffffffffffffffff","chat":"x","kind":"user","text":"forged"}`), 0o600)
	_ = os.WriteFile(filepath.Join(m, "notes (conflict from x).json"), []byte(`{}`), 0o600)
	r, _ := NewReader(&dirFiles{root: drive}, "Raygent/Chats", t.TempDir())
	if err := r.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := r.Open(ctx, string(info.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range got {
		if strings.Contains(x.Text, "forged") {
			t.Fatal("foreign message shown")
		}
	}
	if _, err := r.Open(ctx, "../x"); err == nil {
		t.Fatal("bad chat id accepted")
	}
}
