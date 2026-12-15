package chatlib

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// Files is the part of the Files app a reader needs. It never touches a host path: on a phone
// every Drive folder but Notes is online-only, so bytes come from files.list/files.read plus
// Sol's blob API, whatever the device keeps on disk.
type Files interface {
	// List returns the entries of one Drive folder.
	List(ctx context.Context, dir string) ([]Entry, error)
	// Blob returns the bytes of a blob (at most max).
	Blob(ctx context.Context, hash string, max int64) ([]byte, error)
}

// Entry is one row of a Files listing.
type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // "file" or "dir"
	Size int64  `json:"size"`
	Blob string `json:"blob"`
	Copy bool   `json:"copy"` // a sync conflict copy
}

// Actions calls Sol actions (sollink.Link implements it).
type Actions interface {
	Call(ctx context.Context, action string, args json.RawMessage, person string, wait time.Duration) (json.RawMessage, error)
}

// BlobGetter is sol.API's blob read.
type BlobGetter interface {
	GetBlob(ctx context.Context, hash string, o sol.BlobOptions) (io.ReadCloser, error)
}

type solFiles struct {
	a Actions
	b BlobGetter
}

// NewFiles reads the Drive through the Files app's actions and Sol's blob API.
func NewFiles(a Actions, b BlobGetter) Files { return solFiles{a, b} }

// List handles the Files list shape {path, here, entries:[...]}; a bare array or {items} (older
// builds and fakes) is accepted too.
func (f solFiles) List(ctx context.Context, dir string) ([]Entry, error) {
	b, _ := json.Marshal(map[string]string{"path": dir})
	raw, err := f.a.Call(ctx, "files.list", b, "", 30*time.Second)
	if err != nil {
		return nil, err
	}
	var obj struct {
		Entries []Entry `json:"entries"`
		Items   []Entry `json:"items"`
	}
	if json.Unmarshal(raw, &obj) == nil && (obj.Entries != nil || obj.Items != nil) {
		return append(obj.Entries, obj.Items...), nil
	}
	var arr []Entry
	if err := json.Unmarshal(raw, &arr); err != nil {
		var empty map[string]json.RawMessage
		if json.Unmarshal(raw, &empty) == nil {
			return nil, nil // an empty folder
		}
		return nil, fmt.Errorf("files.list %s: unexpected answer", dir)
	}
	return arr, nil
}

// Blob fetches a blob through the SDK.
func (f solFiles) Blob(ctx context.Context, hash string, max int64) ([]byte, error) {
	rc, err := f.b.GetBlob(ctx, hash, sol.BlobOptions{})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("blob too large")
	}
	return data, nil
}

// Reader keeps a local copy of a Drive chat library for a device that cannot or does not read
// SolDrive on disk (a phone), and reads it with the same strict rules as the folder itself. The
// copy is what a device shows offline: a refresh that fails leaves it as it was.
type Reader struct {
	files  Files
	remote string // the library folder in the Drive, e.g. "Raygent/Chats"
	cache  *Lib
	root   string
}

// NewReader returns a reader that mirrors remote (a Drive folder) into cacheDir.
func NewReader(files Files, remote, cacheDir string) (*Reader, error) {
	l, err := Open(cacheDir, "reader")
	if err != nil {
		return nil, err
	}
	return &Reader{files: files, remote: strings.Trim(remote, "/"), cache: l, root: cacheDir}, nil
}

// Cached is the library as last read, with no network.
func (r *Reader) Cached() *Lib { return r.cache }

const maxMeta = 64 << 10

// Refresh updates the chat list: every chat's meta files. Messages are fetched by Open.
// On error the previous copy stays.
func (r *Reader) Refresh(ctx context.Context) error {
	ents, err := r.files.List(ctx, r.remote)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.Type != "dir" || !chatRE.MatchString(e.Name) {
			continue
		}
		if err := r.pullMetas(ctx, e.Name); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) pullMetas(ctx context.Context, chat string) error {
	ents, err := r.files.List(ctx, path.Join(r.remote, chat))
	if err != nil {
		return err
	}
	dir := filepath.Join(r.root, chat)
	for _, e := range ents {
		if e.Type != "file" || e.Copy || (!metaRE.MatchString(e.Name) && e.Name != tombstoneName) || e.Blob == "" || e.Size > maxMeta {
			continue
		}
		dst := filepath.Join(dir, e.Name)
		if r.sameBlob(dst, e.Blob) {
			continue
		}
		data, err := r.files.Blob(ctx, e.Blob, maxMeta)
		if err != nil {
			return err
		}
		if e.Name == tombstoneName && !validTombstone(chat, data) {
			continue
		}
		if err := writeCache(dst, e.Blob, data); err != nil {
			return err
		}
	}
	return nil
}

// Open fetches the messages of one chat that are not cached yet (messages never change, so a
// cached name is never read again) and returns the chat's messages as the cache holds them.
// If the network fails the cached messages are returned with the error.
func (r *Reader) Open(ctx context.Context, chat string) ([]Message, error) {
	if !chatRE.MatchString(chat) {
		return nil, fmt.Errorf("chatlib: bad chat id %q", chat)
	}
	err := r.pullMessages(ctx, chat)
	msgs, merr := r.cache.Messages(chat)
	if merr != nil {
		return nil, merr
	}
	return msgs, err
}

func (r *Reader) pullMessages(ctx context.Context, chat string) error {
	if err := r.pullMetas(ctx, chat); err != nil {
		return err
	}
	if m, ok := r.cache.mergedMeta(chat); ok && m.Deleted {
		return ErrChatNotFound
	}
	ents, err := r.files.List(ctx, path.Join(r.remote, chat, "m"))
	if err != nil {
		return err
	}
	dir := filepath.Join(r.root, chat, "m")
	for _, e := range ents {
		if e.Type != "file" || e.Copy || !msgRE.MatchString(e.Name) || e.Blob == "" || e.Size > maxText+4096 {
			continue
		}
		dst := filepath.Join(dir, e.Name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		data, err := r.files.Blob(ctx, e.Blob, maxText+4096)
		if err != nil {
			return err
		}
		var m Message
		if json.Unmarshal(data, &m) != nil || m.ID+".json" != e.Name || m.Chat != chat {
			continue // not a message of this chat: ignore, never cache
		}
		if err := writeCache(dst, "", data); err != nil {
			return err
		}
	}
	return nil
}

// sameBlob reports whether dst was written from blob (recorded beside it).
func (r *Reader) sameBlob(dst, blob string) bool {
	b, err := os.ReadFile(dst + ".blob")
	return err == nil && string(b) == blob
}

func writeCache(dst, blob string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if blob != "" {
		if err := os.WriteFile(dst+".blob", []byte(blob), 0o600); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), dst)
}
