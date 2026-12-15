package chatlib

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/apv022/sol/sdk/go/sol"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

const tombstoneName = "deleted.json"
const maxTombstone = 256

var ErrChatNotFound = errors.New("no such chat in the library")
var ErrInvalidChat = errors.New("invalid library chat id")

func tombstone(chat string) []byte              { return []byte(`{"chat":"` + chat + `","deleted":true}` + "\n") }
func validTombstone(chat string, b []byte) bool { return bytes.Equal(b, tombstone(chat)) }

func (l *Lib) markedDeleted(chat string) bool {
	p := filepath.Join(l.root, chat, tombstoneName)
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxTombstone {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && validTombstone(chat, b)
}

// Delete removes only the Library copy. The permanently separate marker cannot be
// overwritten by older per-device metadata exports; session logs and Drive files stay put.
func (l *Lib) Delete(chat string) error {
	if !chatRE.MatchString(chat) {
		return ErrInvalidChat
	}
	if _, ok := l.mergedMeta(chat); !ok {
		return ErrChatNotFound
	}
	return l.recordDelete(chat)
}

// RecordSessionDelete is only for a session whose deletion its owner already confirmed.
// Create the chat folder if the first transcript export never got a chance to run.
func (l *Lib) RecordSessionDelete(chat string) error {
	if !chatRE.MatchString(chat) {
		return ErrInvalidChat
	}
	if err := os.MkdirAll(filepath.Join(l.root, chat), 0700); err != nil {
		return err
	}
	return l.recordDelete(chat)
}

func (l *Lib) recordDelete(chat string) error {
	if l.markedDeleted(chat) {
		return nil
	}
	dir := filepath.Join(l.root, chat)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(tombstone(chat)); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	err = os.Link(f.Name(), filepath.Join(dir, tombstoneName))
	if errors.Is(err, fs.ErrExist) && l.markedDeleted(chat) {
		return nil
	}
	if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

type createFile interface {
	CreateOnce(context.Context, string, []byte) error
}

// Delete on a Files-backed device only works when the shared Drive confirms the marker.
// A stale offline cache is never mutated or treated as authority for a deletion.
func (r *Reader) Delete(ctx context.Context, chat string) error {
	if !chatRE.MatchString(chat) {
		return ErrInvalidChat
	}
	found, deleted, err := r.deleteSource(ctx, chat)
	if err != nil {
		return err
	}
	if !found {
		return ErrChatNotFound
	}
	if deleted {
		return r.pullMetas(ctx, chat)
	}
	f, ok := r.files.(createFile)
	if !ok {
		return errors.New("shared Library deletion needs an updated Files app")
	}
	writeErr := f.CreateOnce(ctx, path.Join(r.remote, chat, tombstoneName), tombstone(chat))
	if err := r.pullMetas(ctx, chat); err != nil {
		return err
	}
	if r.cache.markedDeleted(chat) {
		return nil
	}
	if writeErr != nil {
		return writeErr
	}
	return errors.New("shared Library deletion was not confirmed")
}

// Check current Drive content, not a cached folder from an earlier listing.
func (r *Reader) deleteSource(ctx context.Context, chat string) (found, deleted bool, err error) {
	entries, err := r.files.List(ctx, path.Join(r.remote, chat))
	if err != nil {
		var se *sol.Error
		if errors.As(err, &se) && se.Code == "not_found" {
			return false, false, ErrChatNotFound
		}
		return false, false, err
	}
	for _, e := range entries {
		sub := metaRE.FindStringSubmatch(e.Name)
		if e.Type != "file" || e.Copy || e.Blob == "" || e.Size > maxMeta || (e.Name != tombstoneName && sub == nil) {
			continue
		}
		b, err := r.files.Blob(ctx, e.Blob, maxMeta)
		if err != nil {
			return false, false, err
		}
		if e.Name == tombstoneName {
			if validTombstone(chat, b) {
				return true, true, nil
			}
			continue
		}
		var m Meta
		if json.Unmarshal(b, &m) == nil && m.Chat == chat && m.Device == sub[1] {
			found = true
			deleted = deleted || m.Deleted
		}
	}
	return found, deleted, nil
}

func (f solFiles) CreateOnce(ctx context.Context, p string, data []byte) error {
	cat, ok := f.a.(interface {
		Catalog(context.Context) ([]sol.ActionSpec, error)
	})
	if !ok {
		return errors.New("could not verify create-only Files writes")
	}
	specs, err := cat.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, s := range specs {
		if s.Name == "files.write" && s.Input != nil && s.Input.Properties["exclusive"] != nil {
			b, _ := json.Marshal(map[string]any{"path": p, "text": string(data), "exclusive": true})
			_, err = f.a.Call(ctx, "files.write", b, "", 25*time.Second)
			return err
		}
	}
	return errors.New("update Files before deleting a shared Library copy")
}
