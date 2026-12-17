// Package drive handles owner-selected paths only. No model tool, filesystem
// path, action name or caller-supplied blob reference crosses this boundary.
package drive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/apv022/sol/sdk/go/sol"
)

const MaxText = 64 << 10
const page = 30

type Selection struct {
	Device string `json:"device"`
	Folder string `json:"folder"`
	Name   string `json:"name"`
	Op     string `json:"op"`
	Offset int    `json:"offset"`
}
type Entry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}
type Result struct {
	Entries []Entry `json:"entries,omitempty"`
	Next    int     `json:"next,omitempty"`
	Text    string  `json:"text,omitempty"`
	Problem string  `json:"problem,omitempty"`
}
type Count func(context.Context, []byte) (string, error)

func safe(s string) bool {
	return len(s) > 0 && len(s) <= 255 && !strings.HasPrefix(s, ".") && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "/\\:") && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}
func allowed(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 1024 {
		return false
	}
	parts := strings.Split(s, "/")
	for _, part := range parts {
		if !safe(part) {
			return false
		}
	}
	return !strings.EqualFold(parts[0], "Shared") && (!strings.EqualFold(parts[0], "Raygent") || len(parts) > 1 && parts[0] == "Raygent" && parts[1] == "Workspace")
}

func problem(s string) Result { return Result{Problem: s} }
func Resolve(ctx context.Context, api sol.API, q Selection, count Count) Result {
	denied := problem("Sol could not authorize or retrieve this selection. Check Files and the runner connection.")
	invalid := problem("Choose a visible SolDrive path. Shared folders and private Raygent state are excluded.")
	if api == nil || !allowed(q.Folder) || q.Offset < 0 || q.Offset > 10000 {
		return invalid
	}
	// Call the app SDK directly. Never fall back to sol do or local_path.
	call := func(action, p string, out any) bool {
		args, _ := json.Marshal(map[string]string{"path": p})
		r, e := api.CallAction(ctx, sol.ActionCall{Action: action, Args: args})
		return e == nil && r.Approval == "" && len(r.Output) <= 2<<20 && json.Unmarshal(r.Output, out) == nil
	}
	if q.Op == "list" && q.Name == "" {
		var rows struct {
			Path    string
			Entries []struct {
				Entry
				Path         string
				Copy, Shared bool
			}
		}
		if !call("files.list", q.Folder, &rows) || rows.Path != q.Folder || rows.Entries == nil {
			return denied
		}
		var out Result
		for i, r := range rows.Entries {
			if i < q.Offset || r.Copy || r.Shared || !safe(r.Name) || r.Path != path.Join(q.Folder, r.Name) || !allowed(r.Path) || (r.Type != "file" && r.Type != "dir") {
				continue
			}
			if len(out.Entries) == page {
				out.Next = i
				break
			}
			out.Entries = append(out.Entries, r.Entry)
		}
		return out
	}
	if !safe(q.Name) || q.Offset != 0 || (q.Op != "read" && q.Op != "count" && q.Op != "summary") {
		return invalid
	}
	p := path.Join(q.Folder, q.Name)
	if !allowed(p) {
		return invalid
	}
	type ref struct {
		Path, Blob, From string
		Size             int64
	}
	var f ref
	if !call("files.read", p, &f) || f.Path != p || !strings.HasPrefix(f.Blob, "sha256:") || len(f.Blob) != 71 || f.Size < 0 {
		return denied
	}
	tooBig := problem("Select a UTF-8 text file up to 64 KiB.")
	if f.Size > MaxText {
		return tooBig
	}
	rc, err := api.GetBlob(ctx, f.Blob, sol.BlobOptions{From: f.From})
	if err != nil {
		return denied
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxText+1))
	if err != nil || int64(len(data)) != f.Size || fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != f.Blob {
		return denied
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return tooBig
	}
	var out Result
	switch q.Op {
	case "read":
		out.Text = string(data)
	case "summary":
		out.Text = summary(string(data))
	case "count":
		if count == nil {
			return denied
		}
		out.Text, err = count(ctx, data)
		if err != nil {
			return problem("Private analysis needs rootless Podman and the built Workbox v1 image on this runner.")
		}
	}
	var now ref
	if !call("files.read", p, &now) || now != f || ctx.Err() != nil {
		return denied
	}
	return out
}

// Deterministic extractive overview. No prompts or remote inference.
func summary(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '.' || r == '!' || r == '?' })
	var picks []string
	for _, s := range lines {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if r := []rune(s); len(r) > 240 {
			s = string(r[:240]) + "…"
		}
		picks = append(picks, "• "+s)
		if len(picks) == 3 {
			break
		}
	}
	return fmt.Sprintf("%d words · Opening points\n%s", len(strings.Fields(text)), strings.Join(picks, "\n"))
}
