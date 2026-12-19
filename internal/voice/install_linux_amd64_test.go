package voice

import (
	"archive/tar"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type corruptTransport struct{}

func (corruptTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("corrupted"))}, nil
}
func TestKokoroInstallGuards(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	_ = InstallKokoro(t.Context(), io.Discard, false)
	if files, e := os.ReadDir(base); e != nil || len(files) != 0 {
		t.Fatal("unapproved install wrote files")
	}
	err := archives[0].install(t.Context(), &http.Client{Transport: corruptTransport{}}, base, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatal(err)
	}
	if files, e := os.ReadDir(base); e != nil || len(files) != 0 {
		t.Fatal("corrupt archive left files")
	}
	for _, name := range []string{"../escape", "espeak-ng-data/../escape", "model.onnx"} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		if err := w.WriteHeader(&tar.Header{Name: modelName + "/" + name, Typeflag: tar.TypeSymlink, Linkname: "/tmp"}); err != nil {
			t.Fatal(err)
		}
		w.Close()
		if archives[1].unpack(t.Context(), tar.NewReader(&b), base) == nil {
			t.Fatal("accepted unsafe entry")
		}
	}
	if !canInstall() {
		if InstallKokoro(t.Context(), io.Discard, true) == nil {
			t.Fatal("unpackaged build")
		}
		return
	}
	dest := filepath.Join(base, "raygent", "kokoro-v1")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := InstallKokoro(t.Context(), io.Discard, true); err == nil || !strings.Contains(err.Error(), "untouched") {
		t.Fatal("overwrote partial pack")
	}
}
