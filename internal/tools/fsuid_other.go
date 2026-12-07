//go:build !linux

package tools

func asUser(uid, gid int, f func() error) error { return f() }
