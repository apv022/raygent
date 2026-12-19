package artifact

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestImagePreviewBoundsAndImmutableDocuments(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{nil, []byte("ordinary text"), make([]byte, MaxImageInput+1)} {
		if _, err := s.CreateImage("session", 1, "owner", "", b); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 513, 513))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateImage("session", 1, "owner", "", raw.Bytes()); err == nil {
		t.Fatal("oversize raster accepted")
	}
	raw.Reset()
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	m, err := s.CreateImage("session", 1, "owner", "", raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(m.ID, []byte("# title"), 1, ""); err == nil {
		t.Fatal("image became editable text")
	}
	if _, err := s.Restore(m.ID, 1); err == nil {
		t.Fatal("image became revisioned")
	}
	if _, err := s.Create(New{Session: "session", Kind: Image, Content: raw.Bytes()}); err == nil {
		t.Fatal("document create path accepted image data")
	}
}
