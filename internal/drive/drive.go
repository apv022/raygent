// Package drive saves a user-made artifact into the owner's own Sol Drive through the Files
// app's actions (files.list, files.stat, files.mkdir, files.write), never by writing a host
// path. The save is the owner's: it asks for an action Sol authorizes (and may approve in the
// inbox), never overwrites a file, never renames a folder, confirms the file exists after the
// write and gives back the path and the Files link. A saved file belongs to the user: nothing
// here deletes it, and it does not depend on the chat that made it.
package drive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// Actions calls Sol actions (sollink.Link implements it).
type Actions interface {
	Call(ctx context.Context, action string, args json.RawMessage, person string, wait time.Duration) (json.RawMessage, error)
}

// Cataloger lists action schemas, so the optional "exclusive" input can be feature-detected.
type Cataloger interface {
	Catalog(ctx context.Context) ([]sol.ActionSpec, error)
}

// Purpose picks the default folder.
type Purpose string

const (
	Document Purpose = "document" // documents/
	Download Purpose = "download" // downloads/
)

// Request is one save.
type Request struct {
	// Title names the file (made safe); Ext is "md" or "html" without the dot.
	Title string
	Ext   string
	Text  string
	// Folder is a destination the user chose, relative to their Drive; it is used as given
	// (created if missing) and Purpose is ignored.
	Folder  string
	Purpose Purpose
}

// Saved is a confirmed save.
type Saved struct {
	Path string `json:"path"`
	Blob string `json:"blob,omitempty"`
	Size int64  `json:"size"`
	Link string `json:"link"` // the Files route that opens it, e.g. #/documents/a.md
	// Created is true when this call made the folder.
	CreatedFolder bool `json:"created_folder,omitempty"`
}

// Error is a failed save; Retry says whether trying again may work (the device is offline, Sol
// or Files is not answering) as opposed to a refusal.
type Error struct {
	Msg   string
	Retry bool
	Err   error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

var badName = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)

// FileName makes title a safe file name: no separators, no leading dot, bounded.
func FileName(title, ext string) string {
	t := strings.TrimSpace(badName.ReplaceAllString(title, " "))
	t = strings.Join(strings.Fields(t), " ")
	t = strings.Trim(t, ". ")
	if t == "" {
		t = "artifact"
	}
	if len(t) > 80 {
		t = strings.TrimSpace(t[:80])
	}
	ext = strings.TrimPrefix(strings.ToLower(ext), ".")
	if ext == "" {
		ext = "txt"
	}
	return t + "." + ext
}

// numbered puts " (n)" before the extension: "Report.md" -> "Report (2).md".
func numbered(name string, n int) string {
	ext := path.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
}

type entry struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func call(ctx context.Context, a Actions, action string, in any, out any) error {
	b, _ := json.Marshal(in)
	res, err := a.Call(ctx, action, b, "", 2*time.Minute)
	if err != nil {
		return err
	}
	if out != nil && len(res) > 0 {
		return json.Unmarshal(res, out)
	}
	return nil
}

func isCode(err error, code string) bool {
	var se *sol.Error
	return errors.As(err, &se) && se.Code == code
}

func wrap(what string, err error) *Error {
	retry := isCode(err, "unavailable") || errors.Is(err, context.DeadlineExceeded)
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) {
		retry = true
	}
	msg := what + ": " + strings.TrimPrefix(err.Error(), "sol: ")
	if retry {
		msg += " (nothing was saved; try again when the device is online)"
	}
	return &Error{Msg: msg, Retry: retry, Err: err}
}

// folderFor finds the destination folder: the user's, else an existing documents/downloads
// folder matched without regard to case (never renamed, never duplicated), else a new
// lowercase one.
func folderFor(ctx context.Context, a Actions, r Request) (folder string, created bool, err error) {
	if f := strings.Trim(strings.TrimSpace(r.Folder), "/"); f != "" {
		return f, false, nil
	}
	want := "documents"
	if r.Purpose == Download {
		want = "downloads"
	}
	var root struct {
		Entries []entry `json:"entries"` // the Files app's list shape
		Items   []entry `json:"items"`
	}
	var list []entry
	if err := call(ctx, a, "files.list", map[string]any{"path": ""}, &root); err != nil {
		// An older build answered a bare array.
		if err2 := call(ctx, a, "files.list", map[string]any{"path": ""}, &list); err2 != nil {
			return "", false, wrap("could not read your Drive", err)
		}
	} else {
		list = append(root.Entries, root.Items...)
	}
	for _, e := range list {
		if e.Type == "dir" && strings.EqualFold(e.Name, want) {
			return e.Name, false, nil
		}
	}
	if err := call(ctx, a, "files.mkdir", map[string]any{"path": want}, nil); err != nil {
		return "", false, wrap("could not create the "+want+" folder", err)
	}
	return want, true, nil
}

// exclusiveSupported reports whether files.write takes "exclusive" (Files builds that predate
// it ignore unknown input at best and refuse it at worst, so ask the catalog first).
func exclusiveSupported(ctx context.Context, a Actions) bool {
	c, ok := a.(Cataloger)
	if !ok {
		return false
	}
	specs, err := c.Catalog(ctx)
	if err != nil {
		return false
	}
	for _, s := range specs {
		if s.Name == "files.write" {
			return s.Input != nil && s.Input.Properties["exclusive"] != nil
		}
	}
	return false
}

// Save writes r into the Drive and confirms it.
func Save(ctx context.Context, a Actions, r Request) (Saved, error) {
	if !exclusiveSupported(ctx, a) {
		return Saved{}, &Error{Msg: "Update Files or reconnect to verify create-only writes. Nothing was saved.", Retry: true}
	}
	folder, made, err := folderFor(ctx, a, r)
	if err != nil {
		return Saved{}, err
	}
	if r.Folder != "" { // the user's own folder: make sure it exists, never rename it
		var st entry
		if err := call(ctx, a, "files.stat", map[string]any{"path": folder}, &st); err != nil {
			if !isCode(err, "not_found") {
				return Saved{}, wrap("could not check the folder", err)
			}
			if err := call(ctx, a, "files.mkdir", map[string]any{"path": folder}, nil); err != nil {
				return Saved{}, wrap("could not create the folder", err)
			}
			made = true
		}
	}

	base := FileName(r.Title, r.Ext)
	for n := 1; n <= 50; n++ {
		name := base
		if n > 1 {
			name = numbered(base, n)
		}
		p := folder + "/" + name
		// Pick a name that is free now; "exclusive" then closes the race where available.
		var st entry
		switch err := call(ctx, a, "files.stat", map[string]any{"path": p}, &st); {
		case err == nil:
			continue // taken: never overwrite
		case !isCode(err, "not_found"):
			return Saved{}, wrap("could not check for an existing file", err)
		}
		in := map[string]any{"path": p, "text": r.Text}
		in["exclusive"] = true
		var w struct {
			Path string `json:"path"`
			Blob string `json:"blob"`
			Size int64  `json:"size"`
			URL  string `json:"url"`
		}
		if err := call(ctx, a, "files.write", in, &w); err != nil {
			if isCode(err, "conflict") {
				continue // someone made it in between: the next name
			}
			if isCode(err, "forbidden") {
				return Saved{}, wrap("could not save the file", err)
			}
			return Saved{}, &Error{Msg: "Save unconfirmed. Check the destination and pending approvals before retrying.", Err: err}
		}
		if w.Path == "" {
			w.Path = p
		}
		// Confirm: the file is there, with the bytes we sent.
		var got struct {
			Type string `json:"type"`
			Size int64  `json:"size"`
			Blob string `json:"blob"`
		}
		if err := call(ctx, a, "files.stat", map[string]any{"path": w.Path}, &got); err != nil {
			return Saved{}, &Error{Msg: "the save was not confirmed: " + err.Error() + " (check your Drive before saving again)", Retry: false, Err: err}
		}
		if got.Type != "file" || got.Size != int64(len(r.Text)) {
			return Saved{}, &Error{Msg: fmt.Sprintf("the save was not confirmed: %s is %d bytes, expected %d", w.Path, got.Size, len(r.Text))}
		}
		want := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(r.Text)))
		if w.Path != p || got.Blob != want || w.Blob != want {
			return Saved{}, &Error{Msg: "Save not confirmed. The path or contents changed. Check Files before retrying."}
		}
		link := w.URL
		if link == "" {
			link = "#/" + strings.ToLower(strings.TrimPrefix(w.Path, "/"))
		}
		return Saved{Path: w.Path, Blob: w.Blob, Size: got.Size, Link: link, CreatedFolder: made}, nil
	}
	return Saved{}, &Error{Msg: "could not find a free file name in " + folder}
}
