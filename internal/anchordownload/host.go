package anchordownload

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// Origin comes from Sol's authenticated stream or local owner UI, never
// from request JSON. Pairing proves identity, not transfer authority.
type Origin struct {
	Device string
	Owner  string
}

// Preview is the bounded information to show before giving transfer approval.
// Do not log the raw URL; query strings may contain access tokens.
type Preview struct {
	Runner        string
	SourceHost    string
	RequestDigest string
	Filename      string
	MaxBytes      int64
}

// Host adapts the primitives to an independent runtime capability check.
// Without that check all admission is disabled. This type exposes no endpoint.
type Host struct {
	runner    string
	owner     string
	jobs      *Manager
	grants    *Grants
	authorize func(context.Context, Origin, string) string
}

// NewHost binds the selected device and independent download capability.
// authorize must return the current permission revision, or empty if denied.
// Revocation/regrant must change the revision rather than restoring the old value.
func NewHost(runner, owner string, jobs *Manager, authorize func(context.Context, Origin, string) string) *Host {
	return &Host{runner: runner, owner: owner, jobs: jobs, grants: NewGrants(runner), authorize: authorize}
}

func (h *Host) scope(ctx context.Context, o Origin) string {
	if h.jobs == nil || h.jobs.runner != h.runner || h.owner == "" || h.owner != o.Owner || o.Device == "" || h.authorize == nil {
		return ""
	}
	return h.authorize(ctx, o, h.runner)
}

func grantDevice(device, revision string) string {
	return fmt.Sprintf("%d:%s%s", len(device), device, revision)
}

// Preview shows the source host, selected runner and fixed destination before
// approval. It does not perform DNS lookups or make any network request.
func (h *Host) Preview(ctx context.Context, o Origin, r Request) (Preview, error) {
	if h.scope(ctx, o) == "" || r.ID == "" || len(r.ID) > 128 || r.Runner != h.runner || !validName(r.Name) || len(r.URL) > 4096 {
		return Preview{}, errors.New("download unavailable on selected runner")
	}
	u, err := url.Parse(r.URL)
	if err != nil || !validURL(u) {
		return Preview{}, errors.New("a public HTTPS URL is required")
	}
	return Preview{RequestDigest: fmt.Sprintf("%x", grantKey(o.Device, r)), Runner: r.Runner, SourceHost: u.Hostname(), Filename: r.Name, MaxBytes: MaxBytes}, nil
}

// Approve runs only after the authenticated host-owner UI confirms the exact
// request. The proposing remote device cannot call this using its own identity.
func (h *Host) Approve(ctx context.Context, admin, device Origin, r Request) error {
	if admin.Owner != h.owner || admin.Device != h.runner {
		return errors.New("host approval required")
	}
	if _, err := h.Preview(ctx, device, r); err != nil {
		return err
	}
	revision := h.scope(ctx, device)
	if revision == "" {
		return errors.New("download scope revoked")
	}
	return h.grants.Approve(admin.Device, grantDevice(device.Device, revision), r)
}

// Start rechecks the host capability and consumes the one-time reviewed grant.
func (h *Host) Start(ctx context.Context, o Origin, r Request) (Status, error) {
	if _, err := h.Preview(ctx, o, r); err != nil {
		return Status{}, err
	}
	return h.jobs.Start(o.Device, r, func(id string, request Request) bool {
		revision := h.scope(ctx, o)
		return revision != "" && h.grants.Consume(grantDevice(id, revision), request)
	})
}

// Status is available only to the same owner/device. It takes no raw URL.
func (h *Host) Status(ctx context.Context, o Origin, id string) (Status, bool) {
	if h.scope(ctx, o) == "" {
		return Status{}, false
	}
	return h.jobs.Lookup(o.Device, id)
}

// Cancel remains available to the initiating owner/device after revocation.
func (h *Host) Cancel(o Origin, id string) bool {
	return h.jobs != nil && h.owner != "" && h.owner == o.Owner && o.Device != "" && h.jobs.Cancel(o.Device, id)
}
