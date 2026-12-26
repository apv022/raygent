package jobs

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Check is an internal dispatch flag. Producer payloads are always JSON objects.
const Check = "condition-check"
const Waiting = "waiting for next check"

// A producer only gets a random basename in its existing writable mount.
// Never read, execute, remove or follow anything the producer writes.
type watch struct {
	Root, Name string
	Until      time.Time
}

func (r *record) exhausted() bool { return r.Cap > 0 && r.Starts >= r.Cap }

// Activate is internal to the runner. It cannot be selected by a request
// operation. Recheck the exact target the owner saw before committing.
func (m *Manager) Activate(h Runner, expected Target, q Request, cap int, conditional bool, root string, now time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken || expected.Owner == "" || expected.Device == "" || expected.Session == "" || q.Session != expected.Session {
		return "", ErrUnavailable
	}
	if cap < 1 || cap > 24 || q.Limit > cap {
		return "", ErrUnavailable
	}
	r, e := candidate(q, expected.Owner, expected.Device, h, now)
	if e != nil {
		return "", e
	}
	if !r.Target.same(expected) {
		return "", ErrUnavailable
	}
	r.Cap, r.Conditional, r.Enabled, r.SessionTools, r.Created = cap, conditional, true, true, now
	var prior *record
	if q.ID != "" {
		for _, v := range m.records {
			if v.ID == q.ID && v.Target.same(expected) && v.Revision == q.Revision {
				prior = v
			}
		}
		if prior == nil || prior.Running || prior.Pending != nil || prior.Watch != nil || prior.Kind != "" || q.Kind != "" {
			return "", ErrUnavailable
		}
	} else if len(m.records) >= maxJobs {
		return "", errors.New("remove an old schedule first")
	}
	var base string
	if q.Kind != "" {
		if q.Kind != "completion" || cap != 1 || !filepath.IsAbs(root) || expected.Project != "" && expected.Project != root {
			return "", ErrUnavailable
		}
		base = ".raygent-done-" + rand.Text()
		r.Watch = &watch{Root: root, Name: base, Until: now.Add(48 * time.Hour)}
	}
	for _, old := range m.records {
		if old != prior && old.Enabled && old.Target.same(expected) && old.Kind == q.Kind && old.Prompt == q.Prompt && old.When == q.When && old.Zone == q.Zone {
			return "", errors.New("identical follow-up already active, do not launch a duplicate")
		}
	}
	if prior != nil {
		r.ID, r.History, r.Day, r.Used = prior.ID, prior.History, prior.Day, prior.Used
		*prior = *r
		r = prior
	} else {
		m.records = append(m.records, r)
	}
	r.log(now, "approved in conversation")
	return base, m.save()
}

func (r *record) poll(now time.Time) bool {
	w := r.Watch
	if !now.Before(w.Until) {
		r.end(now, "no completion signal came within 48 hours")
		return true
	}
	root, e := os.OpenRoot(w.Root)
	if e != nil {
		return false
	}
	defer root.Close()
	for _, suffix := range []string{"failed", "ok"} {
		info, e := root.Lstat(w.Name + "." + suffix)
		if e != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			continue
		}
		failed := "0"
		if suffix == "failed" {
			failed = "1"
		}
		key, data, e := counters(&Event{ID: r.ID, Kind: r.Kind, Data: map[string]string{"completed": "1", "failed": failed}}, r.Kind)
		if e != nil || r.Seen[key] {
			return false
		}
		r.Seen[key] = true
		r.Pending = &ticket{At: now, Expires: now.Add(24 * time.Hour), Data: data, Slot: "event:" + key, Why: "background command ended"}
		r.log(now, "completion signal · "+suffix)
		return true
	}
	return false
}

// Stop is an atomic owner-confirmed pause or removal of exactly the revision
// shown to the owner. A removed in-flight job must finish cancellation first.
func (m *Manager) Stop(t Target, id, revision string, remove bool, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return ErrUnavailable
	}
	for i, r := range m.records {
		// Revocation stays available after a model switch.
		if r.ID != id || r.Owner != t.Owner || r.Device != t.Device || r.Node != t.Node || r.Session != t.Session || r.Project != t.Project || r.Revision != revision {
			continue
		}
		if remove {
			if r.Running {
				return errors.New("pause the running job first")
			}
			m.records = append(m.records[:i], m.records[i+1:]...)
		} else {
			if run, ok := m.active[id]; ok {
				run.Cancel()
			}
			if r.Watch != nil && len(r.Seen) > 0 {
				r.Starts = r.Cap
			}
			r.drop(now)
			r.Enabled, r.Next, r.Revision = false, time.Time{}, rand.Text()
			r.log(now, "paused in conversation")
		}
		return m.save()
	}
	return ErrUnavailable
}
