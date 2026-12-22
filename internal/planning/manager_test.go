//go:build linux || darwin

package planning

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, e := time.Parse(time.RFC3339, s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestZone(t *testing.T) {
	for _, q := range []struct{ after, at, zone, want string }{
		{"2026-03-07T08:00:00Z", "02:30", "America/New_York", "2026-03-09T06:30:00Z"},
		{"2026-11-01T04:00:00Z", "01:30", "America/New_York", "2026-11-01T05:30:00Z"},
		{"2026-11-01T05:30:00Z", "01:30", "America/New_York", "2026-11-02T06:30:00Z"},
		{"2026-04-15T23:00:00Z", "08:00", "Asia/Kathmandu", "2026-04-16T02:15:00Z"},
	} {
		got, e := next(instant(t, q.after), q.at, q.zone)
		if e != nil || !got.Equal(instant(t, q.want)) {
			t.Fatal(q, got, e)
		}
	}
	for _, zone := range []string{"", "Local", "Bogus/Unknown"} {
		if _, e := next(time.Now(), "08:00", zone); e == nil {
			t.Fatal(zone)
		}
	}
}

func schedule(t *testing.T, m *Manager) State {
	t.Helper()
	now := instant(t, "2026-12-15T08:00:00Z")
	s, e := m.Change("owner", "runner", Request{Op: "status"}, now)
	if e != nil {
		t.Fatal(e)
	}
	q := Request{Op: "create", At: "09:00", Zone: "UTC", Revision: s.Revision, Notify: true}
	s, e = m.Change("owner", "runner", q, now)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Change("owner", "runner", q, now); e == nil {
		t.Fatal("replayed creation")
	}
	return s
}
func TestRestartAndClaims(t *testing.T) {
	dir := t.TempDir()
	calls, posts := 0, 0
	open := func() *Manager {
		m, e := Open(dir, func(context.Context, string, string, time.Time) (Counts, error) {
			calls++
			if calls == 1 {
				return Counts{}, ErrUnavailable
			}
			return Counts{2, 1, 3}, nil
		}, func(context.Context, string, string, string) error {
			posts++
			return errors.New("disconnected after sending")
		})
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	m := open()
	s := schedule(t, m)
	if _, e := Open(dir, nil, nil); e == nil {
		t.Fatal("second worker acquired lease")
	}
	m.Close()
	m = open()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { m.tick(t.Context(), s.Next) })
	}
	wg.Wait()
	m.Close()
	m = open()
	defer m.Close()
	m.tick(t.Context(), s.Next.Add(time.Hour))
	if calls != 2 || posts != 1 || m.data.Notice != "unconfirmed" || m.data.Status != "completed" {
		t.Fatal(calls, posts, m.data)
	}
	if !strings.Contains(m.Brief("owner", "runner", s.Next), "2 tasks") || m.Brief("owner", "other", s.Next) != "" || m.Brief("owner", "runner", s.Next.Add(24*time.Hour)) != "" {
		t.Fatal("wrong scope or date")
	}
	if _, e := m.Change("other", "runner", Request{Op: "status"}, s.Next); e == nil {
		t.Fatal("wrong owner")
	}
	m.tick(t.Context(), m.data.Next.Add(6*time.Hour))
	if m.data.Status != "missed" || posts != 1 {
		t.Fatal(m.data)
	}
}
func TestCrashAndCancellation(t *testing.T) {
	dir := t.TempDir()
	started := make(chan struct{})
	read := func(ctx context.Context, _, _ string, _ time.Time) (Counts, error) {
		close(started)
		<-ctx.Done()
		return Counts{}, ctx.Err()
	}
	m, e := Open(dir, read, nil)
	if e != nil {
		t.Fatal(e)
	}
	s := schedule(t, m)
	m.data.Last = s.Next
	m.data.Next = s.Next.Add(24 * time.Hour)
	m.data.Status = "running"
	if e = m.save(m.data); e != nil {
		t.Fatal(e)
	}
	m.Close()
	m, e = Open(dir, read, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	m.tick(t.Context(), s.Next)
	if m.data.Status != "interrupted" {
		t.Fatal(m.data)
	}
	done := make(chan struct{})
	due := m.data.Next
	go func() { defer close(done); m.tick(t.Context(), due) }()
	<-started
	if _, e = m.Change("owner", "runner", Request{Op: "cancel", Revision: s.Revision}, due); e != nil {
		t.Fatal(e)
	}
	<-done
	m.tick(t.Context(), due.Add(24*time.Hour))
	if m.data.Status != "cancelled" || m.data.Enabled {
		t.Fatal(m.data)
	}
}

func TestUnavailable(t *testing.T) {
	var reads int
	dir := t.TempDir()
	m, e := Open(dir, func(context.Context, string, string, time.Time) (Counts, error) {
		reads++
		return Counts{}, ErrUnavailable
	}, func(context.Context, string, string, string) error { t.Fatal("posted after failure"); return nil })
	if e != nil {
		t.Fatal(e)
	}
	s := schedule(t, m)
	m.tick(t.Context(), s.Next)
	m.tick(t.Context(), s.Next)
	if reads != 2 || m.data.Status != "failed" || !m.data.Next.After(s.Next) {
		t.Fatal(reads, m.data)
	}
	m.data.Status, m.data.Notice = "completed", "sending"
	if e := m.save(m.data); e != nil {
		t.Fatal(e)
	}
	m.Close()
	m, e = Open(dir, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if m.data.Notice != "unconfirmed" {
		t.Fatal("may replay uncertain notice")
	}
}
