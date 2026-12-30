package solapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/llm/openai"
	"github.com/apv022/raygent/internal/rules"
)

func pictureOwner(e *env) map[string]string {
	return map[string]string{"Sol-Self": "1", "Sol-Person": e.p.ID, "Sol-Device": e.p.Devices[0].ID, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json", "X-Raygent-Settings": "access"}
}

func TestPictureChat(t *testing.T) {
	e := newEnv(t)
	hdr := pictureOwner(e)
	const path = "/api/picture"
	for _, key := range []string{"Sol-Agent", "Sol-Device", "Sol-Person", "Sec-Fetch-Site", "X-Raygent-Settings"} {
		h := pictureOwner(e)
		h[key] = "wrong"
		if status, _ := e.do(t, "POST", path, "{}", h); status != 403 {
			t.Fatal(key, status)
		}
	}
	if status, _ := e.do(t, "POST", path, `{"picture":"file:///etc/hosts"}`, hdr); status != 400 {
		t.Fatal(status)
	}
	img := image.NewRGBA(image.Rect(0, 0, 24, 20))
	for y := range 20 {
		for x := range 24 {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	b.WriteString("discard metadata")
	const prefix = "data:image/jpeg;base64,"
	req := map[string]string{"text": "Which color?", "request_id": strings.Repeat("a", 32), "picture": prefix + base64.StdEncoding.EncodeToString(b.Bytes())}
	send := func() (int, string) { data, _ := json.Marshal(req); return e.do(t, "POST", path, string(data), hdr) }
	if code, _ := send(); code != 409 {
		t.Fatal("unsupported core", code)
	}
	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"red"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	client := &openai.Client{BaseURL: srv.URL}
	newAgent := func(model string) *core.Agent {
		a, err := core.New(core.Options{AgentDir: dir, Node: "test", Decider: rules.New(rules.Config{AgentDir: dir}),
			ListModelChoices: func(context.Context) ([]llm.ModelChoice, error) {
				return []llm.ModelChoice{{ID: "gpt-4o", InputModalities: []string{"text"}}, {ID: "custom", InputModalities: []string{"text", "image"}}}, nil
			}, Models: func(string) (core.Model, error) { return core.Model{Name: model, Client: client}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	unsupported := newAgent("gpt-4o")
	e.app.cfg.Core = unsupported
	if code, body := send(); code != 409 || !strings.Contains(body, "image support") || len(calls) != 0 {
		t.Fatal(code, body)
	}
	unsupported.Close()
	a := newAgent("custom")
	defer a.Close()
	e.app.cfg.Core = a
	code, body := send()
	var out struct{ Session core.SessionID }
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Session == "" {
		t.Fatal(code, body)
	}
	verify := func() {
		if reply, err := a.Wait(t.Context(), out.Session); err != nil || reply != "red" {
			t.Fatal(reply, err)
		}
		var wire struct {
			Messages []struct{ Content json.RawMessage }
		}
		if json.Unmarshal([]byte(<-calls), &wire) != nil {
			t.Fatal("bad chat request")
		}
		var parts []struct {
			Type, Text string
			Image      struct{ URL string } `json:"image_url"`
		}
		if json.Unmarshal(wire.Messages[len(wire.Messages)-1].Content, &parts) != nil || len(parts) != 2 || parts[1].Type != "image_url" || !strings.Contains(parts[0].Text, req["text"]) {
			t.Fatal("missing prompt or pixels")
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(parts[1].Image.URL, prefix))
		if err != nil || bytes.Contains(data, []byte("metadata")) {
			t.Fatal("unstripped data")
		}
		got, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil || got.Bounds() != img.Bounds() {
			t.Fatal("invalid jpeg")
		}
		r, g, b, _ := got.At(2, 2).RGBA()
		if r < 60000 || g > 2000 || b > 2000 {
			t.Fatal("wrong pixels")
		}
	}
	verify()
	prev := req["picture"]
	b.Reset()
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 3, 3)), nil); err != nil {
		t.Fatal(err)
	}
	req["picture"] = prefix + base64.StdEncoding.EncodeToString(b.Bytes())
	if code, _ := send(); code != 409 {
		t.Fatalf("same ID with different image: %d", code)
	}
	req["picture"] = prev
	req["session"] = string(out.Session)
	req["request_id"] = strings.Repeat("b", 32)
	if c, msg := send(); c != 200 {
		t.Fatal(c, msg)
	}
	verify()
	if err := a.Prompt(t.Context(), out.Session, "next"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(t.Context(), out.Session); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(<-calls, prefix) {
		t.Fatal("replayed image")
	}
	if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(path)
			if bytes.Contains(data, []byte(prefix)) {
				t.Error("image persisted")
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPictureOCR(t *testing.T) {
	for _, bin := range []string{"convert", "tesseract"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " unavailable")
		}
	}
	img, err := exec.Command("convert", "-size", "800x230", "xc:white", "-fill", "black", "-font", "DejaVu-Sans", "-pointsize", "54", "-gravity", "center", "-annotate", "0", "GREEN TREE\nOPEN WINDOW", "jpeg:-").Output()
	if err != nil {
		t.Skip("synthetic font unavailable")
	}
	e := newEnv(t)
	code, out := e.do(t, "POST", "/api/picture", `{"ocr":true,"picture":"data:image/jpeg;base64,`+base64.StdEncoding.EncodeToString(img)+`"}`, pictureOwner(e))
	if code != 200 || !strings.Contains(out, "GREEN TREE") {
		t.Fatal(code, out)
	}
}
