package solapp

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"testing"
)

func TestInlineImagePrivateSessionRoute(t *testing.T) {
	e, st := newArtEnv(t)
	id, _ := waitArtifact(t, e)
	other, _ := waitArtifact(t, e)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 5, 3))); err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateImage(string(id), 1, "laptop", "Thumbnail", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/sessions/" + string(id) + "/images/" + m.ID
	if code, _ := e.do(t, "GET", path, "", nil); code != http.StatusForbidden {
		t.Fatalf("non-owner got %d", code)
	}
	if code, _ := e.do(t, "GET", "/api/sessions/"+string(other)+"/images/"+m.ID, "", self); code != http.StatusNotFound {
		t.Fatalf("different session got %d", code)
	}
	if code, _ := e.do(t, "GET", "/api/artifacts/"+m.ID+"/1/view", "", self); code != http.StatusNotFound {
		t.Fatalf("generic document route got %d", code)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
	for k, v := range self {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unsafe response: %+v", resp)
	}
	img, err := png.Decode(resp.Body)
	if err != nil || img.Bounds().Dx() != 5 {
		t.Fatalf("invalid raster: %v", err)
	}
}
