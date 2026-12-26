package proc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sync"
)

// helperArg marks a start of this binary as a helper. Any program that imports this package can
// be its own helper (tests included), because it is handled before main.
const helperArg = "__raygent-box"

func init() {
	if len(os.Args) < 3 || os.Args[1] != helperArg {
		return
	}
	code := 0
	if err := helperMain(os.Args[2], os.Args[3:]); err != nil {
		fmt.Fprintln(os.Stderr, "raygent box helper:", err)
		code = 1
	}
	os.Exit(code)
}

// ServeArgs are the arguments that make the helper binary join or become the keeper whose files
// are in dir, speaking on its stdin and stdout.
func ServeArgs(dir string) []string { return []string{helperArg, "serve", dir} }

// Helper is this binary, for copying into a box: its path and a name that changes with its content.
var Helper = sync.OnceValues(func() (h HelperFile, err error) {
	h.Path, err = os.Executable()
	if err != nil {
		return h, err
	}
	f, err := os.Open(h.Path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return h, err
	}
	h.Name = "helper-" + hex.EncodeToString(sum.Sum(nil))[:16]
	return h, nil
})

// HelperFile is the helper binary on this machine.
type HelperFile struct{ Path, Name string }
