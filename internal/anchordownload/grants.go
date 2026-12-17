package anchordownload

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Grants records short-lived transfer approvals on one host. The adapter must
// authenticate all device IDs independently; never pass request JSON through as
// evidence of the caller's identity.
type Grants struct {
	mu      sync.Mutex
	host    string
	now     func() time.Time
	entries map[[32]byte]time.Time
}

// NewGrants binds the approval store to the verified runner ID.
func NewGrants(host string) *Grants {
	return &Grants{host: host, now: time.Now, entries: make(map[[32]byte]time.Time)}
}

func grantKey(device string, req Request) [32]byte {
	p, _ := json.Marshal(struct {
		Device  string
		Request Request
	}{device, req})
	return sha256.Sum256(p)
}

// Approve is for an explicit confirmation on the authenticated host owner UI.
// Receiving a prepare/request from a paired phone alone must not call Approve.
func (g *Grants) Approve(hostCaller, targetDevice string, req Request) error {
	if g.host == "" || hostCaller != g.host || targetDevice == "" || req.Runner != g.host ||
		req.ID == "" || len(req.ID) > 128 || !validName(req.Name) || len(req.URL) > 4096 {
		return errors.New("download approval refused")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	for k, v := range g.entries {
		if !now.Before(v) {
			delete(g.entries, k)
		}
	}
	if len(g.entries) >= 64 {
		return errors.New("too many outstanding download approvals")
	}
	g.entries[grantKey(targetDevice, req)] = now.Add(5 * time.Minute)
	return nil
}

// Consume grants a single job admission for the exact bound device and request.
func (g *Grants) Consume(device string, req Request) bool {
	if device == "" || req.Runner != g.host {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := grantKey(device, req)
	until, ok := g.entries[key]
	delete(g.entries, key)
	return ok && g.now().Before(until)
}

// Revoke withdraws an unconsumed grant on the authenticated host.
func (g *Grants) Revoke(hostCaller, targetDevice string, req Request) bool {
	if g.host == "" || hostCaller != g.host || targetDevice == "" || req.Runner != g.host {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := grantKey(targetDevice, req)
	_, ok := g.entries[key]
	delete(g.entries, key)
	return ok
}
