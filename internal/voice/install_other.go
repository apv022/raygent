//go:build !linux || !amd64

package voice

import (
	"context"
	"errors"
	"io"
)

func canInstall() bool { return false }
func InstallKokoro(context.Context, io.Writer, bool) error {
	return errors.New("Kokoro requires a Linux x64 runner")
}
