// Package anchordownload implements the bounded file-transfer primitive for an
// explicitly approved Anchor download. It neither authorizes nor queues jobs.
package anchordownload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// MaxBytes bounds a single file, irrespective of HTTP length headers.
const MaxBytes int64 = 64 << 20

var special = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func validURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		u.Fragment == "" && (u.Port() == "" || u.Port() == "443")
}

// Fetch writes one approved HTTPS response to a new flat filename in the
// supplied workspace root. It never follows redirects, proxies environments,
// overwrites an existing name, or executes the result.
func Fetch(ctx context.Context, root *os.Root, rawURL, name string) (int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !validURL(u) {
		return 0, errors.New("a public HTTPS URL without credentials is required")
	}
	t := &http.Transport{
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil || port != "443" {
				return nil, errors.New("invalid download address")
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("download address did not resolve")
			}
			for _, ip := range ips {
				if !public(ip) {
					return nil, errors.New("download address is not public")
				}
			}
			d := net.Dialer{Timeout: 10 * time.Second}
			for _, ip := range ips {
				c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
			}
			return nil, errors.New("download address unavailable")
		},
	}
	defer t.CloseIdleConnections()
	c := &http.Client{Transport: t, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, errors.New("invalid download request")
	}
	if !validName(name) {
		return 0, errors.New("a simple workspace filename is required")
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, errors.New("download request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > MaxBytes {
		return 0, errors.New("response refused: unsuccessful, redirected, or too large")
	}
	return save(ctx, root, name, resp.Body)
}

func validName(name string) bool {
	return len(name) > 0 && len(name) <= 128 && strings.TrimSpace(name) == name &&
		!strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "/\\:\x00\r\n")
}

func save(ctx context.Context, root *os.Root, name string, body io.Reader) (int64, error) {
	if !validName(name) {
		return 0, errors.New("a simple workspace filename is required")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	temp := ".raygent-download-" + hex.EncodeToString(nonce[:])
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	defer root.Remove(temp)
	n, err := io.Copy(f, io.LimitReader(body, MaxBytes+1))
	closeErr := f.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n > MaxBytes {
		return 0, errors.New("download exceeds file limit")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// Link commits a complete file atomically and fails if name already exists,
	// including when the name is a symbolic link.
	if err := root.Link(temp, name); err != nil {
		return 0, err
	}
	return n, nil
}
