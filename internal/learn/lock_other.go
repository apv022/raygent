//go:build !linux && !darwin

package learn

import "sync"

var writes sync.Mutex

func lockDir(string) (func(), error) { writes.Lock(); return writes.Unlock, nil }
