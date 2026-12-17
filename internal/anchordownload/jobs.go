package anchordownload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
)

// Request describes one exact, owner-confirmed transfer on a selected runner.
type Request struct {
	ID     string
	Runner string
	URL    string
	Name   string
}

// Status reports a transfer without disclosing its source URL.
type Status struct {
	Runner string
	Name   string
	State  string
	Bytes  int64
}

type record struct {
	owner  string
	digest [32]byte
	status Status
	cancel context.CancelFunc
}

// Manager owns a transfer queue for a single runner. Durable admission receipts
// prevent interruptions from causing an automatic replay.
type Manager struct {
	mu       sync.Mutex
	lifetime context.Context
	runner   string
	root     *os.Root
	receipts *os.Root
	pending  map[string]*record
	active   bool
	fetch    func(context.Context, *os.Root, string, string) (int64, error)
}

// NewManager needs an already approved workspace root. The caller must
// retain it until all outstanding work has stopped. Receipts must be in a
// separate owner-private, non-mounted directory controlled by Raygent.
func NewManager(lifetime context.Context, runner string, root, receipts *os.Root) *Manager {
	return &Manager{lifetime: lifetime, runner: runner, root: root, receipts: receipts, pending: make(map[string]*record), fetch: Fetch}
}

// Start consumes an independent approval bound to the verified owner and
// the exact request. The UI's claim of consent alone is not an approval.
func (m *Manager) Start(owner string, req Request, consume func(string, Request) bool) (Status, error) {
	if owner == "" || req.ID == "" || len(req.ID) > 128 || req.Runner == "" || req.Runner != m.runner || m.root == nil || m.receipts == nil ||
		!validName(req.Name) || len(req.URL) > 4096 {
		return Status{}, errors.New("invalid download request")
	}
	raw, _ := json.Marshal(req)
	digest := sha256.Sum256(raw)
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.pending[req.ID]; r != nil {
		if r.owner != owner || r.digest != digest {
			return Status{}, errors.New("request ID already used")
		}
		return r.status, nil
	}
	prior, err := m.readReceipt(req.ID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Status{}, errors.New("download receipt unreadable; will not retry")
	}
	if err == nil {
		if prior.Owner != owner || prior.Digest != digest {
			return Status{}, errors.New("request ID already used")
		}
		return prior.Status, nil
	}
	if m.active || len(m.pending) >= 256 || m.lifetime.Err() != nil {
		return Status{}, errors.New("download queue unavailable")
	}
	if consume == nil || !consume(owner, req) {
		return Status{}, errors.New("download approval required")
	}
	ctx, cancel := context.WithCancel(m.lifetime)
	r := &record{owner: owner, digest: digest, status: Status{Runner: req.Runner, Name: req.Name, State: "running"}, cancel: cancel}
	if err := m.admit(req.ID, receipt{Owner: owner, Digest: digest, Status: Status{Runner: req.Runner, Name: req.Name, State: "outcome_unknown"}}); err != nil {
		cancel()
		return Status{}, errors.New("could not persist download receipt; nothing started")
	}
	m.pending[req.ID] = r
	m.active = true
	go func() {
		defer cancel()
		n, err := m.fetch(ctx, m.root, req.URL, req.Name)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.active = false
		switch {
		case err == nil:
			r.status.State = "complete"
			r.status.Bytes = n
		case ctx.Err() != nil:
			r.status.State = "canceled"
		default:
			r.status.State = "failed"
		}
	}()
	return r.status, nil
}

// Lookup returns status only to the same verified owner identity.
func (m *Manager) Lookup(owner, id string) (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.pending[id]
	if r == nil {
		if m.receipts == nil || len(id) > 128 {
			return Status{}, false
		}
		prior, err := m.readReceipt(id)
		if err == nil && prior.Owner == owner {
			return prior.Status, true
		}
		return Status{}, false
	}
	if r.owner != owner {
		return Status{}, false
	}
	return r.status, true
}

// Cancel requests a stop. A completed commit cannot be undone by cancellation.
func (m *Manager) Cancel(owner, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.pending[id]
	if r == nil || r.owner != owner || r.status.State != "running" {
		return false
	}
	r.cancel()
	return true
}

type receipt struct {
	Owner  string
	Digest [32]byte
	Status Status
}

func receiptName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:]) + ".json"
}

func (m *Manager) readReceipt(id string) (receipt, error) {
	var r receipt
	f, err := m.receipts.Open(receiptName(id))
	if err != nil {
		return r, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return r, errors.New("invalid receipt")
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	if err == nil && (r.Owner == "" || r.Status.State != "outcome_unknown" || r.Status.Runner != m.runner) {
		err = errors.New("invalid receipt")
	}
	return r, err
}

func (m *Manager) admit(id string, r receipt) error {
	f, err := m.receipts.OpenFile(receiptName(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(r); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	d, err := m.receipts.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
