// Package localcli connects the terminal to the app already running as this OS user.
package localcli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/version"
	"github.com/apv022/raygent/internal/voice"
	"golang.org/x/sys/unix"
)

func socketDir() (string, error) {
	conf, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(conf, "raygent-terminal"), nil
}

func private(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0077 == 0
}

func checkDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !private(info) {
		return errors.New("Raygent terminal directory must be private and owned by this user")
	}
	return nil
}

func appBinary() string {
	dir := os.Getenv("SOL_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".local", "share", "sol")
		if runtime.GOOS == "darwin" {
			dir = filepath.Join(home, "Library", "Application Support", "Sol")
		} else if base := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(base) {
			dir = filepath.Join(base, "sol")
		}
	}
	return filepath.Join(dir, "apps", "raygent", "raygent")
}

// Serve starts an owner-only Unix endpoint for the existing app core, never a second core.
// The locked file prevents removing a live listener when a second app process starts.
func Serve(ctx context.Context, c core.Core, managed bool) (func(), error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	name := "web"
	if managed {
		name = "managed"
	}
	fd, err := unix.Open(filepath.Join(dir, name+".lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), name+".lock")
	closeLock := true
	defer func() {
		if closeLock {
			_ = lock.Close()
		}
	}()
	if st, err := lock.Stat(); err != nil || !st.Mode().IsRegular() || !private(st) {
		return nil, errors.New("Raygent terminal lock must be a private file owned by this user")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("another Raygent %s terminal service is running: %w", name, err)
	}
	path := filepath.Join(dir, name+".sock")
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 || !private(st) {
			return nil, errors.New("will not replace an untrusted terminal socket path")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	finished := make(chan struct{})
	closeLock = false
	go func() {
		defer close(finished)
		defer lock.Close()
		defer stop()
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			go func() {
				if uid, err := peerUID(conn); err != nil || uid != uint32(os.Geteuid()) {
					_ = conn.Close()
					return
				}
				// Q reads have no deadline once streaming, but idle peers cannot hold it open.
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				done := context.AfterFunc(ctx, func() { _ = conn.Close() })
				defer done()
				remote.ServeLocalConn(ctx, c, conn)
			}()
		}
	}()
	return func() {
		cancel()
		_ = ln.Close()
		<-finished
	}, nil
}

// Connect prefers the managed app. A configured but stopped managed app never forks history
// into standalone Raygent. Standalone behavior is otherwise unchanged.
func Connect(ctx context.Context) (*remote.Client, remote.Info, error) {
	return connect(ctx, true)
}

// ConnectVoice returns only the same user's speech endpoint. Browsing and
// auditioning local voices does not require a chat model or credentials.
func ConnectVoice(ctx context.Context) (func(context.Context, voice.Request) (voice.Result, error), error) {
	c, _, err := connect(ctx, false)
	if err != nil || c == nil {
		return nil, err
	}
	return c.TerminalVoice, nil
}

func connect(ctx context.Context, chat bool) (*remote.Client, remote.Info, error) {
	var empty remote.Info
	dir, err := socketDir()
	if err != nil {
		return nil, empty, err
	}
	_, binErr := os.Stat(appBinary())
	managed := binErr == nil
	if exe, err := os.Executable(); err == nil {
		// Also recognize an app launched from a custom Sol directory, even if
		// this SSH session didn't inherit the daemon's SOL_DIR.
		parent := filepath.Dir(exe)
		managed = managed || filepath.Base(exe) == "raygent" &&
			filepath.Base(parent) == "raygent" && filepath.Base(filepath.Dir(parent)) == "apps"
	}
	if err := checkDir(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if managed {
				return nil, empty, errors.New("start or update Raygent in Sol; its terminal endpoint is not ready")
			}
			return nil, empty, nil
		}
		return nil, empty, err
	}
	for _, name := range []string{"managed", "web"} {
		path := filepath.Join(dir, name+".sock")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if name == "managed" && managed {
				return nil, empty, errors.New("start or update Raygent in Sol; its terminal endpoint is not ready")
			}
			continue
		} else if err != nil {
			return nil, empty, err
		}
		dial := func(ctx context.Context) (net.Conn, error) {
			if err := checkDir(dir); err != nil {
				return nil, err
			}
			st, err := os.Lstat(path)
			if err != nil {
				return nil, err
			}
			if st.Mode()&os.ModeSocket == 0 || !private(st) {
				return nil, errors.New("Raygent terminal socket must be private and owned by this user")
			}
			conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", path)
			if err != nil {
				return nil, err
			}
			if uid, err := peerUID(conn.(*net.UnixConn)); err != nil || uid != uint32(os.Geteuid()) {
				_ = conn.Close()
				return nil, errors.New("Raygent terminal server does not belong to this OS user")
			}
			return conn, nil
		}
		probe, cancel := context.WithTimeout(ctx, 4*time.Second)
		client := remote.NewClient(dial, "local Raygent")
		info, err := client.Hello(probe)
		cancel()
		if err != nil {
			return nil, empty, fmt.Errorf("Raygent %s service is not ready: %w", name, err)
		}
		if info.Version != version.Version {
			return nil, empty, fmt.Errorf("Raygent terminal version %s differs from the running app %s; run the binary from your Sol app install (see Headless server in the README)", version.Version, info.Version)
		}
		if (chat && !info.ModelConfigured) || remote.State(info, nil) != remote.StateReady {
			return nil, empty, errors.New("configure or select the model runner in Raygent before starting a terminal session")
		}
		return remote.NewClient(dial, info.Node), info, nil
	}
	return nil, empty, nil
}
