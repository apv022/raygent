// Package chatlib is the one chat library every Raygent device shares through Sol Drive
// (SolDrive/Raygent/Chats), whichever device runs the work. Conversations are synced, not
// execution: only transcript text and small facts about a chat are written. Never provider
// keys, tokens, approval grants, tool output, jobs, leases or anything that could replay a
// task; reading a library never starts, resumes or authorizes anything.
//
// The layout is built so a file-syncing folder cannot corrupt it:
//
//	<root>/<chat>/m/<message-id>.json   one immutable file per message, created once
//	<root>/<chat>/meta.<device>.json    one device's view of the title, mode and flags
//
// A device writes only its own meta file and creates message files that do not exist, so two
// devices never write the same path. Message IDs are derived from the writing device, session
// and sequence, so writing the same message again (a reconnect, a second export) is a no-op,
// and a view merges by ID, so a duplicate can't appear. Names that don't match the strict
// patterns (a sync conflict copy, a stray file) are ignored.
package chatlib

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Message kinds.
const (
	KindUser      = "user"
	KindAssistant = "assistant"
	KindError     = "error"
	KindArtifact  = "artifact" // a reference (id, rev, title, kind); content stays in the artifact store
)

const maxText = 256 << 10

var (
	chatRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	msgRE    = regexp.MustCompile(`^[0-9a-f]{24}\.json$`)
	deviceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	metaRE   = regexp.MustCompile(`^meta\.([A-Za-z0-9][A-Za-z0-9_.-]{0,63})\.json$`)
)

// Message is one turn element of a chat.
type Message struct {
	ID     string    `json:"id"`
	Chat   string    `json:"chat"`
	Kind   string    `json:"kind"`
	Text   string    `json:"text,omitempty"`
	Time   time.Time `json:"time"`
	Device string    `json:"device"` // the device whose agent produced it
	Seq    int64     `json:"seq"`    // its event number in that device's session log
	// Artifact is set for KindArtifact.
	Artifact *ArtifactRef `json:"artifact,omitempty"`
}

// ArtifactRef points at an artifact revision.
type ArtifactRef struct {
	ID     string `json:"id"`
	Rev    int    `json:"rev"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
}

// Meta is what a device knows about a chat besides its messages.
type Meta struct {
	Chat     string    `json:"chat"`
	Title    string    `json:"title"`
	Mode     string    `json:"mode,omitempty"`
	Device   string    `json:"device"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"` // when this device last changed the meta
	Archived bool      `json:"archived,omitempty"`
	Deleted  bool      `json:"deleted,omitempty"`
}

// Lib is one device's handle on the shared folder.
type Lib struct {
	metaMu       sync.Mutex
	root, device string
}

// Open returns the library at root for this device, creating the folder (owner only).
func Open(root, device string) (*Lib, error) {
	if !deviceRE.MatchString(device) {
		return nil, fmt.Errorf("chatlib: bad device name %q", device)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &Lib{root: root, device: device}, nil
}

// ID is the stable message ID for event seq of a session owned by device.
func ID(device, session string, seq int64) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", device, session, seq)))
	return hex.EncodeToString(h[:12])
}

func (l *Lib) chatDir(chat string) (string, error) {
	if !chatRE.MatchString(chat) {
		return "", fmt.Errorf("chatlib: bad chat id %q", chat)
	}
	return filepath.Join(l.root, chat), nil
}

// Append writes m if no message with its ID exists, and reports whether it did. The same message
// again is a no-op; the same ID with different content keeps the first (messages are immutable,
// and an ID is derived from where the message came from, so this means a corrupted copy).
func (l *Lib) Append(m Message) (bool, error) {
	dir, err := l.chatDir(m.Chat)
	if err != nil {
		return false, err
	}
	if prev, ok := l.mergedMeta(m.Chat); ok && prev.Deleted {
		return false, nil
	}
	if !msgRE.MatchString(m.ID + ".json") {
		return false, fmt.Errorf("chatlib: bad message id %q", m.ID)
	}
	if len(m.Text) > maxText {
		m.Text = m.Text[:maxText]
	}
	switch m.Kind {
	case KindUser, KindAssistant, KindError, KindArtifact:
	default:
		return false, fmt.Errorf("chatlib: unknown kind %q", m.Kind)
	}
	if m.Device == "" {
		m.Device = l.device
	}
	mdir := filepath.Join(dir, "m")
	if err := os.MkdirAll(mdir, 0o700); err != nil {
		return false, err
	}
	final := filepath.Join(mdir, m.ID+".json")
	if _, err := os.Lstat(final); err == nil {
		return false, nil
	}
	b, _ := json.Marshal(m)
	tmp, err := os.CreateTemp(mdir, ".tmp-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	// Link, not rename: it fails if the name exists, so a concurrent writer never overwrites.
	if err := os.Link(tmp.Name(), final); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// SetMeta replaces this device's meta file for the chat (atomically; only this device's own).
func (l *Lib) SetMeta(m Meta) error {
	l.metaMu.Lock()
	defer l.metaMu.Unlock()
	dir, err := l.chatDir(m.Chat)
	if err != nil {
		return err
	}
	if prev, ok := l.mergedMeta(m.Chat); ok && prev.Deleted && !m.Deleted {
		return nil
	}
	m.Device = l.device
	if m.Updated.IsZero() {
		m.Updated = time.Now().UTC()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(m)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "meta."+l.device+".json"))
}

// Chats lists the chats, newest activity first. Per chat the newest meta wins (by Updated, then
// device name, so every device settles on the same answer), except that Created is the earliest
// seen. Deleted chats are left out.
func (l *Lib) Chats() ([]Meta, error) {
	ents, err := os.ReadDir(l.root)
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range ents {
		if !e.IsDir() || !chatRE.MatchString(e.Name()) {
			continue
		}
		m, ok := l.mergedMeta(e.Name())
		if ok && !m.Deleted {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return out[i].Chat < out[j].Chat
	})
	return out, nil
}

func (l *Lib) mergedMeta(chat string) (Meta, bool) {
	if l.markedDeleted(chat) {
		return Meta{Chat: chat, Deleted: true}, true
	}
	dir := filepath.Join(l.root, chat)
	ents, _ := os.ReadDir(dir)
	var best Meta
	found := false
	for _, e := range ents {
		sub := metaRE.FindStringSubmatch(e.Name())
		if sub == nil || e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var m Meta
		if err != nil || json.Unmarshal(b, &m) != nil || m.Chat != chat || m.Device != sub[1] {
			continue // a torn or foreign file: skip it, the others still count
		}
		// Chat IDs are never reused. An offline export cannot resurrect a shared delete.
		if m.Deleted {
			return m, true
		}
		if !found {
			best, found = m, true
			continue
		}
		created := best.Created
		if m.Created.Before(created) && !m.Created.IsZero() || created.IsZero() {
			created = m.Created
		}
		if m.Updated.After(best.Updated) || (m.Updated.Equal(best.Updated) && m.Device > best.Device) {
			best = m
		}
		best.Created = created
	}
	return best, found
}

// Messages returns the chat's messages in order (time, then device, then seq), one per ID.
func (l *Lib) Messages(chat string) ([]Message, error) {
	dir, err := l.chatDir(chat)
	if err != nil {
		return nil, err
	}
	if meta, ok := l.mergedMeta(chat); ok && meta.Deleted {
		return nil, nil
	}
	ents, err := os.ReadDir(filepath.Join(dir, "m"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Message
	for _, e := range ents {
		if e.IsDir() || !msgRE.MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "m", e.Name()))
		var m Message
		if err != nil || json.Unmarshal(b, &m) != nil || m.ID+".json" != e.Name() || m.Chat != chat || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Time.Equal(b.Time) {
			return a.Time.Before(b.Time)
		}
		if a.Device != b.Device {
			return a.Device < b.Device
		}
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		return strings.Compare(a.ID, b.ID) < 0
	})
	return out, nil
}

// Meta returns the merged meta of one chat (false when there is none or it was deleted).
func (l *Lib) Meta(chat string) (Meta, bool) {
	if !chatRE.MatchString(chat) {
		return Meta{}, false
	}
	m, ok := l.mergedMeta(chat)
	return m, ok && !m.Deleted
}
