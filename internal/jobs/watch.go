package jobs

import (
	"os"
	"time"
)

// A completion job from before the schedule tool. Nothing makes new ones, old ones still report.
// A producer only gets a random basename in its existing writable mount.
// Never read, execute, remove or follow anything the producer writes.
type watch struct {
	Root, Name string
	Until      time.Time
}

func (r *record) exhausted() bool { return r.Cap > 0 && r.Starts >= r.Cap }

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
