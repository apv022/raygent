//go:build unix

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The owner's login shell says what their commands see. It is asked once, and again only when
// its files change: they may start things.
func TestLoginEnvironment(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", bash)
	t.Setenv("RAYGENT_SECRET", "x")
	rc := filepath.Join(home, ".bash_profile")
	write := func(s string) {
		if err := os.WriteFile(rc, []byte("echo noise; echo ran >> $HOME/runs\n"+s+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runs := func() int { b, _ := os.ReadFile(filepath.Join(home, "runs")); return strings.Count(string(b), "ran") }
	write("export TOOL=one PATH=$HOME/tools:$PATH")
	l := &loginEnv{}
	got := l.get()
	l.get()
	if !slices.Contains(got, "TOOL=one") || !strings.Contains(strings.Join(got, "\n"), "PATH="+home+"/tools:") || slices.Contains(got, "RAYGENT_SECRET=x") || runs() != 1 {
		t.Fatalf("%d runs, %q", runs(), got)
	}
	write("export TOOL=second")
	if got = l.get(); !slices.Contains(got, "TOOL=second") || runs() != 2 {
		t.Fatalf("after a change: %d runs, %q", runs(), got)
	}
	write("exit 3") // a broken one leaves the defaults
	if got = l.get(); !slices.Contains(got, "HOME="+home) || l.next.IsZero() {
		t.Fatal(got)
	}
}
