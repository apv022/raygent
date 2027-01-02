package phonon

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const preference = "speech.json"

// Load is node-local. Before Phonon the browser stored only an engine name
// in localStorage. Both legacy choices (and a clean install) start with Toby.
// Never rewrite settings or delete the owner's old files on read.
func Load(dir string) Selection {
	if dir == "" {
		return Default()
	}
	name := filepath.Join(dir, preference)
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1024 {
		return Default()
	}
	f, err := os.Open(name)
	if err != nil {
		return Default()
	}
	defer f.Close()
	var s Selection
	b, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil || json.Unmarshal(b, &s) != nil || !s.Known() {
		return Default()
	}
	return s
}

// Known checks the model/language pair even on a client without the payload.
// The runner must also validate the actual pack before a change is saved.
func (s Selection) Known() bool {
	for _, m := range Checkpoints {
		if m.ID != s.Model {
			continue
		}
		for _, v := range Catalog {
			if v.ID == s.Voice && v.Language == m.Language {
				return true
			}
		}
	}
	return false
}

func Save(dir string, s Selection) error {
	if !s.Known() {
		return ErrSelection
	}
	failed := errors.New("Could not save the voice on this device.")
	if dir == "" || os.MkdirAll(dir, 0700) != nil {
		return failed
	}
	f, err := os.CreateTemp(dir, ".speech-*")
	if err != nil {
		return failed
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(dir, preference)) != nil {
		return failed
	}
	return nil
}

// Selected applies a device preference to the presets available on the runner.
// This is a read-time fallback only. Connecting back restores the saved voice.
func Selected(packs []Pack, saved Selection) (Selection, error) {
	p, v, err := Resolve(packs, saved, true)
	if err != nil {
		return Selection{}, err
	}
	return Selection{Model: p.ID, Voice: v.ID}, nil
}
