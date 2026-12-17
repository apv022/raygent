//go:build !linux

package runner

import (
	"errors"
	"os"
)

func fileIdentity(os.FileInfo) (string, error) {
	return "", errors.New("select a Linux runner with rootless Podman for Coder")
}
