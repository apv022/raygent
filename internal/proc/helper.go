package proc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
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

// Helper names the program at path after its content, for copying it into a box.
func Helper(path string) (HelperFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return HelperFile{}, err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return HelperFile{}, err
	}
	return HelperFile{Path: path, Name: "helper-" + hex.EncodeToString(sum.Sum(nil))[:16]}, nil
}

// HelperFile is a helper program on this machine and its name in a box.
type HelperFile struct{ Path, Name string }
