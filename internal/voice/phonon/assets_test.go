package phonon

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedCatalog(t *testing.T) {
	files := Bundle()
	if len(files) != 45 || Checkpoints[0].ID != English || Checkpoints[0].License != "apache-2.0" {
		t.Fatal("unexpected bundle")
	}
	for _, f := range files {
		if b, err := hex.DecodeString(f.Digest); err != nil || len(b) != 32 || f.Size <= 0 || !filepath.IsLocal(f.Path) {
			t.Fatal(f)
		}
	}
	ids := map[string]bool{}
	groups := map[string]int{}
	for _, v := range Catalog {
		if ids[v.ID] || len(v.ID) != 16 || len(v.Digest) != 64 || !filepath.IsLocal(v.File().Path) {
			t.Fatalf("bad catalog entry %+v", v)
		}
		ids[v.ID] = true
		if v.Language == "en" {
			groups[v.Locale]++
		}
		if v.ID == Toby && (v.Name != "Toby" || v.Locale != "en-gb") {
			t.Fatal(v)
		}
	}
	if !ids[Toby] || groups["en-gb"] != 15 || groups["en-us"] != 15 || groups["characters"] != 12 {
		t.Fatal(groups)
	}
	for _, m := range Checkpoints[1:] {
		if m.License != "cc-by-nc-4.0" || len(m.Files) != 3 || len(m.Revision) != 40 || len(m.Files[2].Digest) != 64 {
			t.Fatal(m)
		}
		known := false
		for _, v := range Catalog {
			if (Selection{Model: m.ID, Voice: v.ID}).Known() {
				known = true
				if v.Language != m.Language {
					t.Fatal(v, m)
				}
			}
		}
		if !known {
			t.Fatalf("no compatible preset for %s", m.ID)
		}
	}
}

func TestPinVerification(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("test")
	digest := sha256.Sum256(payload)
	f := File{"fixture", 4, hex.EncodeToString(digest[:])}
	path := filepath.Join(dir, f.Path)
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tEst"), 0600); err != nil {
		t.Fatal(err)
	}
	if f.Verify(dir) == nil {
		t.Fatal("accepted different bytes of the same size")
	}
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	f.Path = "link"
	if f.Verify(dir) == nil {
		t.Fatal("accepted a symlink")
	}
}

func TestVoicePreferences(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "settings.toml")
	original := "agent_name = 'Saved name'\n"
	if err := os.WriteFile(legacy, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", `{"engine":"piper"}`, `{"engine":"kokoro"}`, `{"model":"31m-en","voice":"../../private"}`, strings.Repeat("x", 1025)} {
		if err := os.WriteFile(filepath.Join(dir, preference), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if Load(dir) != Default() {
			t.Fatal("missing Toby fallback")
		}
	}
	us := Selection{English, "D6COLz20Hw7uh3UK"}
	if err := Save(dir, us); err != nil || Load(dir) != us {
		t.Fatal(Load(dir), err)
	}
	if f, err := os.Stat(filepath.Join(dir, preference)); err != nil || f.Mode().Perm() != 0600 {
		t.Fatal("unsafe preference permissions")
	}
	if Save(dir, Selection{"40m-fr", Toby}) == nil || Load(dir) != us {
		t.Fatal("incompatible voice persisted")
	}
	packs := []Pack{{Checkpoint: Checkpoints[0], Voices: []Preset{{ID: Toby}}}}
	if _, _, err := Resolve(packs, us, false); err == nil {
		t.Fatal("silent substitution on explicit selection")
	}
	if s, err := Selected(packs, Load(dir)); s != Default() || err != nil || Load(dir) != us {
		t.Fatal("fallback overwrote a saved voice")
	}
	if b, err := os.ReadFile(legacy); err != nil || string(b) != original {
		t.Fatal("overwrote other settings")
	}
}

// The gated 40M weights are not needed here. Sparse fixtures exercise the
// on-disk layout and language filter, then must fail content verification.
func TestLocalPackDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AppData", filepath.Join(home, "appdata"))
	cfg, err := os.UserConfigDir()
	if err != nil || !strings.HasPrefix(cfg, home+string(filepath.Separator)) {
		t.Fatal("non-isolated config", cfg, err)
	}
	payload := filepath.Join(home, "application", "voice")
	var model Checkpoint
	var coralie, toby Preset
	for _, m := range Checkpoints {
		if m.ID == "40m-fr" {
			model = m
		}
	}
	for _, v := range Catalog {
		switch v.ID {
		case "ZeSg853xFACESHHI":
			coralie = v
		case Toby:
			toby = v
		}
	}
	if model.ID == "" || coralie.Language != "fr" || toby.Language != "en" {
		t.Fatal("catalog fixtures missing")
	}
	pack := filepath.Join(cfg, "raygent", "phonon", model.ID)
	makeFile := func(f File) {
		t.Helper()
		name := filepath.Join(pack, f.Path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(name, f.Size); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range model.Files {
		makeFile(f)
	}
	makeFile(toby.File())
	if len(Packs(payload)) != 0 {
		t.Fatal("cross-language preset admitted")
	}
	makeFile(coralie.File())
	got := Packs(payload)
	if len(got) != 1 || got[0].ID != model.ID || len(got[0].Voices) != 1 || got[0].Voices[0].ID != coralie.ID {
		t.Fatal("incorrect pack", got)
	}
	if _, _, err := Resolve(got, Selection{model.ID, Toby}, false); err == nil {
		t.Fatal("English voice on French checkpoint")
	}
	if _, v, err := Resolve(got, Selection{model.ID, coralie.ID}, false); err != nil || v.ID != coralie.ID {
		t.Fatal(v, err)
	}
	if model.Files[0].Verify(pack) == nil || coralie.File().Verify(pack) == nil {
		t.Fatal("accepted fake local files by size")
	}
	if err := os.Truncate(filepath.Join(pack, model.Files[2].Path), 10); err != nil {
		t.Fatal(err)
	}
	if len(Packs(payload)) != 0 {
		t.Fatal("truncated model offered")
	}
}
