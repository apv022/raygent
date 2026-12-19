package artifact

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
)

const MaxImageInput = 2 << 20
const maxImagePixels = 256 * 1024

// CreateImage is only called by the core after an authorized image fetch. Decode
// bounded raster files and re-encode them before serving anything to a browser.
// The encoded PNG fits the existing private artifact protocol's text field.
func (s *Store) CreateImage(session string, turn int64, owner, alt string, raw []byte) (Meta, error) {
	if len(raw) == 0 || len(raw) > MaxImageInput {
		return Meta{}, ErrTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return Meta{}, errors.New("unsupported image or thumbnail too large")
	}
	img, got, err := image.Decode(bytes.NewReader(raw))
	if err != nil || got != format || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return Meta{}, errors.New("invalid image")
	}
	var encoded bytes.Buffer
	b64 := base64.NewEncoder(base64.StdEncoding, &encoded)
	err = png.Encode(b64, img)
	closeErr := b64.Close()
	if err != nil || closeErr != nil || encoded.Len() > MaxBytes {
		return Meta{}, ErrTooLarge
	}
	return s.create(New{Session: session, Turn: turn, Owner: owner, Title: alt, Kind: Image, Content: encoded.Bytes()})
}

// ImageBytes decodes a normalized artifact with a wire-size limit.
func ImageBytes(content []byte) ([]byte, error) {
	if len(content) > MaxBytes {
		return nil, ErrTooLarge
	}
	return io.ReadAll(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(content)))
}
