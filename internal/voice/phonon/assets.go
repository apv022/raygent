// Package phonon describes exactly the local Phonon checkpoints and catalog
// files Raygent accepts. The release builder imports the same pins. No path
// from an API or a settings file is passed to the filesystem.
package phonon

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	English = "31m-en"
	Toby    = "dME3IWyZBvmh1n1q"
)

type File struct {
	Path   string
	Size   int64
	Digest string
}

type Checkpoint struct {
	ID       string `json:"id"`
	Language string `json:"language"`
	License  string `json:"license"`
	Revision string `json:"-"`
	Files    []File `json:"-"`
}

type Preset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"`
	Locale   string `json:"locale"`
	Gender   string `json:"gender,omitempty"`
	Digest   string `json:"-"`
}

func (v Preset) File() File {
	return File{"voices/" + v.ID + ".safetensors", 256136, v.Digest}
}

type Pack struct {
	Checkpoint
	Voices []Preset `json:"voices"`
	Dir    string   `json:"-"`
}

type Selection struct {
	Model string `json:"model"`
	Voice string `json:"voice"`
}

func Default() Selection { return Selection{Model: English, Voice: Toby} }

// Bundle is the only release payload. This does not include the upstream
// default voice, any speech encoder, or other checkpoints.
func Bundle() []File {
	files := append([]File(nil), Checkpoints[0].Files...)
	for _, v := range Catalog {
		if v.Language == "en" {
			files = append(files, v.File())
		}
	}
	return files
}

func directory(path string) bool { st, err := os.Lstat(path); return err == nil && st.IsDir() }
func (f File) present(dir string) bool {
	st, err := os.Lstat(filepath.Join(dir, f.Path))
	return err == nil && st.Mode().IsRegular() && st.Size() == f.Size
}

// Verify checks every shipped input with SHA-256. For optional gated
// checkpoints, the publisher exposes the two small JSON files as Git blob
// IDs. We still require a pinned SHA-256 for every model and every voice.
func (f File) Verify(dir string) error {
	mismatch := fmt.Errorf("invalid Phonon asset %s", f.Path)
	if !f.present(dir) {
		return mismatch
	}
	r, err := os.Open(filepath.Join(dir, f.Path))
	if err != nil {
		return mismatch
	}
	defer r.Close()
	sum, want := sha256.New(), f.Digest
	if strings.HasPrefix(want, "git:") {
		sum = sha1.New() // Git object identity for optional metadata only
		fmt.Fprintf(sum, "blob %d\x00", f.Size)
		want = strings.TrimPrefix(want, "git:")
	}
	if n, err := io.Copy(sum, io.LimitReader(r, f.Size+1)); err != nil || n != f.Size || hex.EncodeToString(sum.Sum(nil)) != want {
		return mismatch
	}
	return nil
}

// Packs only lists files for known checkpoint/locale pairs. Startup verifies
// their contents, then ptts checks tensor shapes and speaker projection.
// An optional pack must live on the selected runner, outside the app bundle.
func Packs(payload string) []Pack {
	config, err := os.UserConfigDir()
	var out []Pack
	for _, m := range Checkpoints {
		dir := filepath.Join(payload, m.ID)
		if m.ID != English {
			if err != nil || !filepath.IsAbs(config) {
				continue
			}
			dir = filepath.Join(config, "raygent", "phonon", m.ID)
		}
		if !directory(dir) || !directory(filepath.Join(dir, "voices")) {
			continue
		}
		complete := true
		for _, f := range m.Files {
			complete = complete && f.present(dir)
		}
		if !complete {
			continue
		}
		p := Pack{Checkpoint: m, Dir: dir}
		for _, v := range Catalog {
			if v.Language == m.Language && v.File().present(dir) {
				p.Voices = append(p.Voices, v)
			}
		}
		if len(p.Voices) > 0 {
			out = append(out, p)
		}
	}
	return out
}

var ErrSelection = errors.New("That Phonon voice or model is unavailable on this runner.")

// Resolve accepts IDs only. Explicit API selection and preview are strict.
// A stale saved choice falls back to Toby without overwriting preferences.
func Resolve(packs []Pack, choice Selection, fallback bool) (Pack, Preset, error) {
	if choice.Model == "" {
		choice.Model = English
	}
	if choice.Voice == "" && choice.Model == English {
		choice.Voice = Toby
	}
	for _, p := range packs {
		if p.ID == choice.Model {
			for _, v := range p.Voices {
				if v.ID == choice.Voice {
					return p, v, nil
				}
			}
		}
	}
	if fallback && choice != Default() {
		return Resolve(packs, Default(), false)
	}
	return Pack{}, Preset{}, ErrSelection
}
