package evals

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Scenarios in boxes use real rootless Podman with its own image store, never the owner's
// containers. Both Raygent images are the same public fixture: Debian with Python, a C
// compiler, make and git, so no package mirror is needed.
const (
	boxFixture = "docker.io/library/python:3.13"
	coderTag   = "localhost/raygent-coder:v1"
	chatTag    = "localhost/raygent-workbox:v1"
)

func boxStore() string {
	home, _ := os.UserHomeDir()
	return cmp.Or(os.Getenv("RAYGENT_EVALS_STORE"), filepath.Join(home, ".cache", "raygent-evals"))
}

// boxEnv is the environment of a box scenario. HOME stays real: rootless Podman needs it.
func boxEnv(home string) map[string]string {
	env := map[string]string{"HOME": home, "RAYGENT_PODMAN": "", "CONTAINERS_STORAGE_CONF": filepath.Join(boxStore(), "storage.conf")}
	for _, f := range []string{os.Getenv("CONTAINERS_CONF"), filepath.Join(home, ".config", "containers", "containers.conf")} {
		if _, err := os.Stat(f); f != "" && err == nil {
			env["CONTAINERS_CONF"] = f
			break
		}
	}
	return env
}

func podmanCmd(env []string, args ...string) (string, error) {
	c := exec.Command("podman", args...)
	c.Env = env
	out, err := c.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("podman %s: %s", args[0], oneLine(string(out), 300))
	}
	return string(out), nil
}

// boxProblem prepares the store and the images; it returns why boxes can't run here, or "".
var boxProblem = sync.OnceValue(func() string {
	if os.Getuid() == 0 {
		return "rootless Podman needs a normal user; run internal/evals/box.sh"
	}
	home, _ := os.UserHomeDir()
	store := boxStore()
	if err := os.MkdirAll(store, 0o700); err != nil {
		return err.Error()
	}
	run := filepath.Join(os.TempDir(), fmt.Sprintf("raygent-evals-%d", os.Getuid()))
	conf := fmt.Sprintf("[storage]\ndriver = \"overlay\"\ngraphroot = %q\nrunroot = %q\n", filepath.Join(store, "storage"), run)
	if err := os.WriteFile(filepath.Join(store, "storage.conf"), []byte(conf), 0o600); err != nil {
		return err.Error()
	}
	env := os.Environ()
	for k, v := range boxEnv(home) {
		env = append(env, k+"="+v)
	}
	if _, err := podmanCmd(env, "image", "exists", boxFixture); err != nil {
		if _, err := podmanCmd(env, "pull", boxFixture); err != nil {
			return err.Error()
		}
	}
	for _, t := range []string{coderTag, chatTag} {
		if _, err := podmanCmd(env, "tag", boxFixture, t); err != nil {
			return err.Error()
		}
	}
	if out, err := podmanCmd(env, "run", "--rm", "--pull=never", "--network=none", coderTag, "sh", "-c", "git --version && cc --version && make --version"); err != nil || !strings.Contains(out, "git version") {
		return fmt.Sprint("the fixture image does not run: ", err, out)
	}
	return ""
})

// cleanBoxes removes the containers a scenario left in the suite's own store.
func cleanBoxes(env []string) {
	podmanCmd(env, "rm", "-f", "-a", "-t", "0")
}
