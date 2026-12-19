// Package artifact keeps Raygent's artifacts: typed documents (a self-contained HTML page, a
// Markdown document) attached to the session turn that made them, with immutable revisions.
//
// Layout, under the node's state directory (artifacts stay on the node, like session logs, and
// are private until the owner shares one):
//
//	artifacts/<id>/meta.json   Meta: title, kind, origin session and turn, revision lineage
//	artifacts/<id>/<n>.<ext>   revision n, never rewritten
//
// Invariants:
//   - a revision's content never changes once written; Save and Restore add a revision;
//   - every file is written to a temporary name, synced and renamed, so a crash leaves the
//     previous state, never half a file;
//   - ids and revision numbers from clients are checked before they touch a path;
//   - content is data: nothing here runs, parses or follows it.
package artifact

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kind is an artifact's type.
type Kind string

const (
	HTML     Kind = "html"     // a self-contained page, shown only in an isolated frame
	Image    Kind = "image"    // normalized PNG from an authorized web fetch, never an editable document
	Markdown Kind = "markdown" // a document, rendered by the UI's escaping Markdown renderer
)

// Limits.
const (
	MaxBytes = 2 << 20 // one revision
	MaxRevs  = 200     // revisions of one artifact
	maxTitle = 120
)

// Errors.
var (
	ErrNotFound = errors.New("artifact not found")
	ErrTooLarge = fmt.Errorf("an artifact revision is limited to %d MB", MaxBytes>>20)
	ErrBadKind  = errors.New("artifact kind must be html or markdown")
	ErrTooMany  = fmt.Errorf("an artifact keeps at most %d revisions; duplicate it to go on", MaxRevs)
)

// Rev is one revision.
type Rev struct {
	N      int       `json:"n"`
	Parent int       `json:"parent,omitempty"` // the revision it was made from; 0 for the first
	Time   time.Time `json:"time"`
	Size   int       `json:"size"`
	Note   string    `json:"note,omitempty"` // "created", "edited", "restored from 2"
}

// Meta is an artifact as listed.
type Meta struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Kind    Kind      `json:"kind"`
	Session string    `json:"session"`        // the session that made it
	Turn    int64     `json:"turn,omitempty"` // Seq of the prompt it answers
	Owner   string    `json:"owner"`          // node
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Rev     int       `json:"rev"` // current revision
	Revs    []Rev     `json:"revs"`
}

// New describes an artifact to create.
type New struct {
	Session string
	Turn    int64
	Owner   string
	Title   string
	Kind    Kind
	Content []byte
}

// Store is a directory of artifacts. It is safe for concurrent use in one process.
type Store struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

var idRE = regexp.MustCompile(`^a-[0-9a-f]{16}$`)

// Open returns the store in dir, creating it.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, now: time.Now}, nil
}

func ext(k Kind) string {
	if k == Image {
		return ".png.b64"
	}
	if k == HTML {
		return ".html"
	}
	return ".md"
}

func check(k Kind, content []byte) error {
	if k != HTML && k != Markdown {
		return ErrBadKind
	}
	if len(content) > MaxBytes {
		return ErrTooLarge
	}
	if !utf8.Valid(content) {
		return errors.New("artifact content must be UTF-8 text")
	}
	return nil
}

func cleanTitle(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > maxTitle {
		t = string(r[:maxTitle-1]) + "…"
	}
	if t == "" {
		t = "Untitled"
	}
	return t
}

// Create saves a new artifact as revision 1.
func (s *Store) Create(n New) (Meta, error) {
	if err := check(n.Kind, n.Content); err != nil {
		return Meta{}, err
	}
	return s.create(n)
}

func (s *Store) create(n New) (Meta, error) {
	if n.Session == "" {
		return Meta{}, errors.New("an artifact belongs to a session")
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Meta{}, err
	}
	now := s.now().UTC()
	m := Meta{ID: "a-" + hex.EncodeToString(b[:]), Title: cleanTitle(n.Title), Kind: n.Kind, Session: n.Session,
		Turn: n.Turn, Owner: n.Owner, Created: now, Updated: now}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(s.dir, m.ID), 0o700); err != nil {
		return Meta{}, err
	}
	return s.addLocked(m, n.Content, 0, "created")
}

// addLocked writes revision len(Revs)+1 and then the meta that points at it.
func (s *Store) addLocked(m Meta, content []byte, parent int, note string) (Meta, error) {
	if len(m.Revs) >= MaxRevs {
		return Meta{}, ErrTooMany
	}
	n := len(m.Revs) + 1
	if err := writeAtomic(filepath.Join(s.dir, m.ID, fmt.Sprintf("%d%s", n, ext(m.Kind))), content); err != nil {
		return Meta{}, err
	}
	now := s.now().UTC()
	m.Revs = append(m.Revs, Rev{N: n, Parent: parent, Time: now, Size: len(content), Note: note})
	m.Rev, m.Updated = n, now
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return Meta{}, err
	}
	if err := writeAtomic(filepath.Join(s.dir, m.ID, "meta.json"), b); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// Save adds a revision with new content, made from revision parent (0: the current one).
func (s *Store) Save(id string, content []byte, parent int, note string) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.getLocked(id)
	if err != nil {
		return Meta{}, err
	}
	if err := check(m.Kind, content); err != nil {
		return Meta{}, err
	}
	if parent == 0 {
		parent = m.Rev
	}
	if parent < 1 || parent > len(m.Revs) {
		return Meta{}, fmt.Errorf("artifact %s has no revision %d", id, parent)
	}
	if note == "" {
		note = "edited"
	}
	return s.addLocked(m, content, parent, note)
}

// Restore makes a new revision with the content of revision rev; history is never rewritten.
func (s *Store) Restore(id string, rev int) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.getLocked(id)
	if err != nil {
		return Meta{}, err
	}
	if m.Kind == Image {
		return Meta{}, ErrBadKind
	}
	b, err := s.contentLocked(m, rev)
	if err != nil {
		return Meta{}, err
	}
	return s.addLocked(m, b, rev, fmt.Sprintf("restored from %d", rev))
}

// Duplicate makes a new artifact in the same session from revision rev (0: the current one),
// titled "Copy of …". The copy starts its own history at revision 1; the original is unchanged.
func (s *Store) Duplicate(id string, rev int) (Meta, error) {
	s.mu.Lock()
	m, err := s.getLocked(id)
	var b []byte
	if err == nil {
		if rev == 0 {
			rev = m.Rev
		}
		b, err = s.contentLocked(m, rev)
	}
	s.mu.Unlock()
	if err != nil {
		return Meta{}, err
	}
	return s.Create(New{Session: m.Session, Turn: m.Turn, Owner: m.Owner, Title: "Copy of " + m.Title, Kind: m.Kind, Content: b})
}

// Rename changes the title (the revisions are unchanged).
func (s *Store) Rename(id, title string) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.getLocked(id)
	if err != nil {
		return Meta{}, err
	}
	m.Title = cleanTitle(title)
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return Meta{}, err
	}
	return m, writeAtomic(filepath.Join(s.dir, m.ID, "meta.json"), b)
}

// Get returns an artifact's meta.
func (s *Store) Get(id string) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *Store) getLocked(id string) (Meta, error) {
	if !idRE.MatchString(id) {
		return Meta{}, ErrNotFound
	}
	b, err := os.ReadFile(filepath.Join(s.dir, id, "meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Meta{}, ErrNotFound
	}
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil || m.ID != id {
		return Meta{}, fmt.Errorf("artifact %s is damaged", id)
	}
	return m, nil
}

// Content returns revision rev of an artifact (0: the current one).
func (s *Store) Content(id string, rev int) (Meta, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.getLocked(id)
	if err != nil {
		return Meta{}, nil, err
	}
	if rev == 0 {
		rev = m.Rev
	}
	b, err := s.contentLocked(m, rev)
	return m, b, err
}

func (s *Store) contentLocked(m Meta, rev int) ([]byte, error) {
	if rev < 1 || rev > len(m.Revs) {
		return nil, fmt.Errorf("artifact %s has no revision %d", m.ID, rev)
	}
	return os.ReadFile(filepath.Join(s.dir, m.ID, fmt.Sprintf("%d%s", rev, ext(m.Kind))))
}

// List returns the artifacts of a session ("" for all), oldest first.
func (s *Store) List(session string) ([]Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := []Meta{}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		m, err := s.getLocked(e.Name())
		if err != nil || (session != "" && m.Session != session) {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// DeleteSession removes the artifacts a session made (when the session is deleted).
func (s *Store) DeleteSession(session string) error {
	list, err := s.List(session)
	if err != nil || session == "" {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for _, m := range list {
		errs = append(errs, os.RemoveAll(filepath.Join(s.dir, m.ID)))
	}
	return errors.Join(errs...)
}

// writeAtomic writes b to p through a synced temporary file and a rename.
func writeAtomic(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
