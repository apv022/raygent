//go:build !linux && !darwin

package planning

import "os"

func lockDir(string) (*os.File, error) { return nil, ErrUnavailable }
