package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// No staging directory. stdin is a read-only pipe, stdout a fixed pair of
// numbers. Even an abandoned job expires in Podman and has no volume or log.
func privateArgs(name string) []string {
	return []string{"run", "-i", "--rm", "--name", name, "--timeout=20", "--log-driver=none", "--pull=never", "--network=none", "--no-hosts", "--http-proxy=false", "--read-only", "--read-only-tmpfs=false", "--cap-drop=all", "--security-opt=no-new-privileges", "--pids-limit=32", "--memory=128m", DefaultImage, "python3", "-I", "-B", "-c", `import sys
s=sys.stdin.buffer.read(65537).decode("utf-8")
print(len(s.split()),len(s.splitlines()))`}
}

func CountPrivate(ctx context.Context, input []byte) (string, error) {
	if len(input) > 64<<10 {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	p := &Podman{WorkDir: "."} // Status only. No workspace or custom image.
	if err := p.Status(ctx); err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	name := "raygent-private-" + hex.EncodeToString(b[:])
	cmd := exec.CommandContext(ctx, p.bin(), privateArgs(name)...)
	cmd.Env = os.Environ()
	cmd.Stdin = bytes.NewReader(input)
	var out bounded
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		p.removePrivate(name)
		return "", err
	}
	var words, lines int
	if _, err := fmt.Sscan(out.String(), &words, &lines); err != nil || words < 0 || lines < 0 || words > len(input) || lines > len(input) {
		return "", ErrUnavailable
	}
	return fmt.Sprintf("%d words · %d lines", words, lines), nil
}

type bounded struct{ b bytes.Buffer }

func (w *bounded) Write(b []byte) (int, error) {
	if len(b)+w.b.Len() > 64 {
		return 0, errors.New("invalid private result")
	}
	return w.b.Write(b)
}
func (w *bounded) String() string { return w.b.String() }

func (p *Podman) removePrivate(name string) {
	cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	p.podman(cleanup, "rm", "-f", "--time", "0", "--ignore", name)
}
