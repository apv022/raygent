package voice

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/config"
	"golang.org/x/sys/unix"
)

//go:embed helper
var helper embed.FS

func canInstall() bool {
	for _, name := range []string{"worker", "LICENSE"} {
		if st, err := fs.Stat(helper, "helper/"+name); err != nil || st.Size() == 0 {
			return false
		}
	}
	return true
}

const runtimeName = "sherpa-onnx-v1.12.23-linux-x64-shared"
const modelName = "kokoro-en-v0_19"

type archive struct{ tag, name, sum string }

var archives = []archive{
	{"v1.12.23", runtimeName, "db01ace06659c1adb6706c8bf26d2e51d2af20b87a560d1368458bfdbe3989a9"},
	{"tts-models", modelName, "912804855a04745fa77a30be545b3f9a5d15c4d66db00b88cbcd4921df605ac7"},
}

func InstallKokoro(ctx context.Context, out io.Writer, approved bool) error {
	base, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(base) {
		return errors.New("need an absolute user config directory")
	}
	root := filepath.Join(base, "raygent")
	dest := filepath.Join(root, "kokoro-v1")
	fmt.Fprintln(out, "Kokoro English on this computer only. About 333 MiB from k2-fsa/sherpa-onnx on GitHub. Allow 800 MiB free, about 382 MiB installed. Piper stays selected by default.")
	if pack() != "" {
		fmt.Fprintln(out, "Already installed. Reopen Settings and select Kokoro.")
		return nil
	}
	if !canInstall() {
		return errors.New("missing embedded helper. Use the official Linux x64 build with Kokoro support")
	}
	if !approved {
		fmt.Fprintln(out, "To approve the download here, run raygent kokoro install --yes")
		return nil
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root || strings.Contains(root, ":") {
		return errors.New("use a local config directory without links or colons")
	}
	if drive := config.SolDrive(); drive != "" {
		real, e := filepath.EvalSymlinks(drive)
		rel, rerr := filepath.Rel(real, root)
		if e != nil || rerr != nil || filepath.IsLocal(rel) {
			return errors.New("keep Kokoro outside SolDrive")
		}
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("existing or inaccessible kokoro-v1 directory left untouched")
	}
	var stat unix.Statfs_t
	if err = unix.Statfs(root, &stat); err != nil {
		return err
	}
	if stat.Bavail*uint64(stat.Bsize) < 800<<20 {
		return errors.New("need 800 MiB free in the runner config directory")
	}
	tmp, err := os.MkdirTemp(root, ".kokoro-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	client := &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" || r.URL.Host != "release-assets.githubusercontent.com" {
			return errors.New("unexpected download redirect")
		}
		return nil
	}}
	for _, a := range archives {
		if err := a.install(ctx, client, tmp, out); err != nil {
			return fmt.Errorf("%s: %w", a.name, err)
		}
	}
	for name, mode := range map[string]os.FileMode{"worker": 0700, "LICENSE": 0600} {
		b, err := helper.ReadFile("helper/" + name)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(tmp, name), b, mode); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "Testing speech locally…")
	if checkPack(tmp) == "" {
		return errors.New("incomplete speech pack")
	}
	worker, err := openWorker(tmp)
	if err != nil {
		return errors.New("incomplete pack or incompatible helper")
	}
	test, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	done := make(chan []byte, 1)
	go func() { done <- worker.generate("Voice test.") }()
	select {
	case wav := <-done:
		worker.stop()
		if len(wav) <= 44 {
			return errors.New("speech test failed")
		}
	case <-test.Done():
		_ = worker.cmd.Process.Kill()
		<-done
		worker.stop()
		return test.Err()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	fmt.Fprintln(out, "Installed. Reopen Settings on your client and choose Kokoro under Speaking voice. Select Piper there to switch back.")
	return nil
}

func (a archive) install(ctx context.Context, c *http.Client, dir string, out io.Writer) error {
	fmt.Fprintln(out, "Downloading", a.name)
	req, err := http.NewRequestWithContext(ctx, "GET", "https://github.com/k2-fsa/sherpa-onnx/releases/download/"+a.tag+"/"+a.name+".tar.bz2", nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return errors.New("download failed. Check runner connectivity")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("download returned HTTP %d", res.StatusCode)
	}
	f, err := os.CreateTemp(dir, "archive-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	for n := int64(0); ; {
		count, e := io.CopyN(io.MultiWriter(h, f), res.Body, 32<<20)
		n += count
		fmt.Fprintf(out, "  %d MiB received\n", n>>20)
		if n > 350<<20 {
			return errors.New("unexpected download size")
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != a.sum {
		return errors.New("checksum mismatch")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	fmt.Fprintln(out, "Verified SHA-256. Unpacking", a.name)
	return a.unpack(ctx, tar.NewReader(bzip2.NewReader(f)), dir)
}

func (a archive) unpack(ctx context.Context, tr *tar.Reader, dir string) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h, e := tr.Next()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		rel, ok := strings.CutPrefix(h.Name, a.name+"/")
		if !ok || !fs.ValidPath(rel) {
			return errors.New("invalid pack path")
		}
		if a.name == runtimeName {
			if rel != "lib/libonnxruntime.so" && rel != "lib/libsherpa-onnx-c-api.so" {
				continue
			}
		} else if rel != "model.onnx" && rel != "voices.bin" && rel != "tokens.txt" && rel != "LICENSE" && rel != "README.md" && !strings.HasPrefix(rel, "espeak-ng-data/") {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return errors.New("invalid pack entry")
		}
		if rel == "LICENSE" {
			rel = "MODEL-LICENSE"
		}
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
}
