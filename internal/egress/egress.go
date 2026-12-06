// Package egress is the sandbox's only route to the network (spec section 5,
// "Egress proxy"): a small HTTP proxy that the core serves on a Unix socket per
// sandboxed command.
//
// Invariants:
//   - Every connection is decided before any byte reaches the destination: first
//     the Decide callback (the rules engine) on the host and port the client
//     asked for, then the proxy's own address policy on every IP the host
//     resolves to.
//   - The proxy resolves a name once and dials the IP it checked, never the name,
//     so a DNS answer that changes between the check and the dial (DNS
//     rebinding) cannot reach an address the policy refused.
//   - HTTPS is never intercepted. CONNECT is spliced byte for byte after the
//     decision; the proxy sees only the host and port from the CONNECT line.
//   - Plain HTTP is forwarded only for absolute http:// URIs, one request per
//     client connection, and always to the host named in the URI (the Host
//     header is rewritten to match), so a request cannot be steered to another
//     virtual host after the decision.
//   - Every connection, allowed or not, is reported once through Log, with its
//     byte counts, after it ends.
//   - The session label comes from the listener the core opened for that
//     session (Serve's argument), never from anything the client sends.
package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Decision asks the rules engine whether session may connect to host:port.
// host is exactly what the client asked for: a DNS name or an IP literal
// (IPv6 without brackets). reason is shown in logs and in the refusal.
type Decision func(session, host string, port int) (allowed bool, reason string)

// Record is one proxied connection (CONNECT) or request (plain HTTP).
type Record struct {
	Session  string
	Method   string // CONNECT, or the HTTP method of a forwarded request
	Host     string // as the client asked for it
	Port     int
	Addr     string // the IP:port actually dialled; empty when nothing was dialled
	Allowed  bool   // the final decision: rules and address policy
	Reason   string // why, from the rules or the address policy
	BytesOut int64  // sandbox to destination
	BytesIn  int64  // destination to sandbox
	Start    time.Time
	Duration time.Duration
	Err      string // transport error, if any
}

// IPCheck reports whether the proxy may dial addr, and why not.
type IPCheck func(addr netip.Addr) (ok bool, reason string)

// Proxy is the egress proxy. The zero value is not usable: Decide is required.
// Fields must not change while Serve runs.
type Proxy struct {
	// Decide is asked once per connection or request. Required.
	Decide Decision
	// Log receives one Record per connection or request, after it ends. Optional.
	// It may be called from many goroutines at once.
	Log func(Record)
	// CheckIP is the address policy applied after resolution. Nil means
	// PublicOnly. It cannot be loosened by Decide: both must allow.
	CheckIP IPCheck
	// Resolve looks up host. Nil means net.DefaultResolver. Tests replace it.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial connects to an IP:port. Nil means a net.Dialer with DialTimeout.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// DialTimeout bounds resolution plus dialling. Zero means 15 seconds.
	DialTimeout time.Duration
	// HeaderTimeout bounds reading a request line and headers. Zero means 30 seconds.
	HeaderTimeout time.Duration
}

// Serve accepts connections on l and proxies them for session until ctx is
// done or l fails. When ctx is done it closes l and every open connection.
// It returns nil after ctx is done or l is closed.
func (p *Proxy) Serve(ctx context.Context, l net.Listener, session string) error {
	if p.Decide == nil {
		return errors.New("egress: Proxy.Decide is required")
	}
	var (
		mu    sync.Mutex
		conns = map[net.Conn]struct{}{}
		wg    sync.WaitGroup
	)
	stop := context.AfterFunc(ctx, func() {
		l.Close()
		mu.Lock()
		for c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	defer stop()
	defer wg.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		mu.Lock()
		conns[c] = struct{}{}
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.handle(ctx, c, session)
			c.Close()
			mu.Lock()
			delete(conns, c)
			mu.Unlock()
		}()
	}
}

func (p *Proxy) handle(ctx context.Context, c net.Conn, session string) {
	ht := p.HeaderTimeout
	if ht == 0 {
		ht = 30 * time.Second
	}
	c.SetReadDeadline(time.Now().Add(ht))
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			writeStatus(c, http.StatusBadRequest, "malformed request")
		}
		return
	}
	c.SetReadDeadline(time.Time{})
	if req.Method == http.MethodConnect {
		p.connect(ctx, c, br, req, session)
		return
	}
	p.forward(ctx, c, req, session)
}

// connect handles CONNECT host:port: decide, dial, reply 200, then splice.
func (p *Proxy) connect(ctx context.Context, c net.Conn, br *bufio.Reader, req *http.Request, session string) {
	rec := Record{Session: session, Method: http.MethodConnect, Start: time.Now()}
	defer func() { p.log(rec) }()
	host, port, err := splitHostPort(req.RequestURI, 0)
	if err != nil {
		rec.Reason = "bad CONNECT target: " + err.Error()
		writeStatus(c, http.StatusBadRequest, rec.Reason)
		return
	}
	rec.Host, rec.Port = host, port
	up, code := p.open(ctx, &rec)
	if up == nil {
		writeStatus(c, code, rec.Reason)
		return
	}
	defer up.Close()
	// Close the upstream side too when the session's proxy shuts down, so a
	// splice blocked reading from the destination ends.
	defer context.AfterFunc(ctx, func() { up.Close() })()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		rec.Err = err.Error()
		return
	}
	// Bytes the client sent right after the CONNECT header (TLS ClientHello
	// pipelining) are already in br; reading from br, not c, forwards them.
	out, in, err := splice(up, c, br)
	rec.BytesOut, rec.BytesIn = out, in
	if err != nil {
		rec.Err = err.Error()
	}
	rec.Duration = time.Since(rec.Start)
}

// forward handles one absolute-URI plain HTTP request and closes the connection.
func (p *Proxy) forward(ctx context.Context, c net.Conn, req *http.Request, session string) {
	rec := Record{Session: session, Method: req.Method, Start: time.Now()}
	defer func() { p.log(rec) }()
	if req.URL == nil || req.URL.Scheme != "http" || req.URL.Host == "" {
		rec.Reason = "only CONNECT and absolute http:// URIs are proxied"
		writeStatus(c, http.StatusBadRequest, rec.Reason)
		return
	}
	host, port, err := splitHostPort(req.URL.Host, 80)
	if err != nil {
		rec.Reason = "bad URL host: " + err.Error()
		writeStatus(c, http.StatusBadRequest, rec.Reason)
		return
	}
	rec.Host, rec.Port = host, port
	up, code := p.open(ctx, &rec)
	if up == nil {
		writeStatus(c, code, rec.Reason)
		return
	}
	defer up.Close()
	defer context.AfterFunc(ctx, func() { up.Close() })()

	// Send the request in origin form to the host we decided on. Clearing
	// req.Host makes Write use URL.Host, so the Host header matches the decision.
	req.Host = ""
	req.RequestURI = ""
	for _, h := range hopHeaders(req.Header) {
		req.Header.Del(h)
	}
	req.Close = true
	upc := &countConn{Conn: up}
	err = req.Write(upc)
	rec.BytesOut = upc.written.Load()
	if err != nil {
		rec.Err = err.Error()
		writeStatus(c, http.StatusBadGateway, "upstream write failed")
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(upc), req)
	if err != nil {
		rec.Err = err.Error()
		rec.BytesIn = upc.read.Load()
		writeStatus(c, http.StatusBadGateway, "upstream response failed")
		return
	}
	for _, h := range hopHeaders(resp.Header) {
		resp.Header.Del(h)
	}
	resp.Close = true
	err = resp.Write(c)
	resp.Body.Close()
	rec.BytesIn = upc.read.Load()
	if err != nil {
		rec.Err = err.Error()
	}
	rec.Duration = time.Since(rec.Start)
}

// open decides, resolves, checks and dials. On refusal or failure it returns
// nil and the HTTP status to answer with; rec says why.
func (p *Proxy) open(ctx context.Context, rec *Record) (net.Conn, int) {
	allowed, reason := p.Decide(rec.Session, rec.Host, rec.Port)
	rec.Allowed, rec.Reason = allowed, reason
	if !allowed {
		if rec.Reason == "" {
			rec.Reason = "denied by rules"
		}
		return nil, http.StatusForbidden
	}
	timeout := p.DialTimeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addrs, err := p.resolve(dctx, rec.Host)
	if err != nil || len(addrs) == 0 {
		rec.Allowed = false
		rec.Reason = "cannot resolve " + rec.Host
		if err != nil {
			rec.Err = err.Error()
		}
		return nil, http.StatusBadGateway
	}
	check := p.CheckIP
	if check == nil {
		check = PublicOnly
	}
	var ok []netip.Addr
	var refused string
	for _, a := range addrs {
		a = a.Unmap()
		if good, why := check(a); good {
			ok = append(ok, a)
		} else if refused == "" {
			refused = fmt.Sprintf("%s resolves to %s: %s", rec.Host, a, why)
		}
	}
	if len(ok) == 0 {
		rec.Allowed = false
		rec.Reason = refused
		return nil, http.StatusForbidden
	}
	dial := p.Dial
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	var lastErr error
	for _, a := range ok {
		addr := netip.AddrPortFrom(a, uint16(rec.Port)).String()
		c, err := dial(dctx, "tcp", addr)
		if err == nil {
			rec.Addr = addr
			return c, 0
		}
		lastErr = err
	}
	rec.Err = lastErr.Error()
	return nil, http.StatusBadGateway
}

func (p *Proxy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if p.Resolve != nil {
		return p.Resolve(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (p *Proxy) log(r Record) {
	if r.Duration == 0 {
		r.Duration = time.Since(r.Start)
	}
	if p.Log != nil {
		p.Log(r)
	}
}

// splitHostPort parses host:port (IPv6 in brackets). def is used when the port
// is missing; zero means the port is required.
func splitHostPort(s string, def int) (string, int, error) {
	host, ps, err := net.SplitHostPort(s)
	if err != nil {
		if def == 0 {
			return "", 0, err
		}
		host, ps = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"), strconv.Itoa(def)
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("bad port %q", ps)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return "", 0, errors.New("empty host")
	}
	return host, port, nil
}

// hopHeaders lists the hop-by-hop headers of h, which a proxy must not forward
// (RFC 9110 section 7.6.1), including any named in Connection.
func hopHeaders(h http.Header) []string {
	hs := []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}
	for _, v := range h.Values("Connection") {
		for _, f := range strings.Split(v, ",") {
			if f = strings.TrimSpace(f); f != "" {
				hs = append(hs, f)
			}
		}
	}
	return hs
}

func writeStatus(w io.Writer, code int, reason string) {
	reason = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, reason)
	body := reason + "\n"
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nX-Raygent-Egress: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, http.StatusText(code), reason, len(body), body)
}

// splice copies in both directions until both are done. Each side's write half
// is closed when the other side's read half ends, so half-closed connections
// keep working. It returns bytes client->up and up->client.
func splice(up, client net.Conn, clientR io.Reader) (out, in int64, err error) {
	type result struct {
		n   int64
		err error
	}
	outc := make(chan result, 1)
	go func() {
		n, err := io.Copy(up, clientR)
		closeWrite(up)
		outc <- result{n, err}
	}()
	in, errIn := io.Copy(client, up)
	closeWrite(client)
	r := <-outc
	if r.err != nil {
		return r.n, in, r.err
	}
	return r.n, in, errIn
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
		return
	}
	c.Close()
}

type countConn struct {
	net.Conn
	read, written atomic.Int64
}

func (c *countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.read.Add(int64(n))
	return n, err
}

func (c *countConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.written.Add(int64(n))
	return n, err
}

var (
	cgnat  = netip.MustParsePrefix("100.64.0.0/10")  // carrier-grade NAT; also Alibaba's metadata 100.100.100.200
	thisNw = netip.MustParsePrefix("0.0.0.0/8")      // "this network"
	bench  = netip.MustParsePrefix("198.18.0.0/15")  // benchmarking, sometimes used by transparent proxies
	resv   = netip.MustParsePrefix("240.0.0.0/4")    // reserved, includes broadcast
	nat64  = netip.MustParsePrefix("64:ff9b::/96")   // well-known NAT64: check the embedded IPv4
	nat64l = netip.MustParsePrefix("64:ff9b:1::/48") // local-use NAT64
)

// NoLocal refuses addresses that are never a legitimate sandbox destination:
// loopback (the core's own web port lives there), link-local (cloud metadata at
// 169.254.169.254 and fe80::/10), unspecified, multicast and reserved
// addresses. It allows private LAN ranges; use it only when rules are meant to
// reach machines on the local network.
func NoLocal(a netip.Addr) (bool, string) {
	a = a.Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		return NoLocal(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	switch {
	case !a.IsValid():
		return false, "invalid address"
	case a.IsUnspecified() || thisNw.Contains(a):
		return false, "unspecified address"
	case a.IsLoopback():
		return false, "loopback address"
	case a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast():
		return false, "link-local address (cloud metadata lives here)"
	case a.IsMulticast() || a.IsInterfaceLocalMulticast():
		return false, "multicast address"
	case resv.Contains(a) || nat64l.Contains(a):
		return false, "reserved address"
	case a == netip.MustParseAddr("fd00:ec2::254"):
		return false, "cloud metadata address"
	}
	return true, ""
}

// PublicOnly is the default policy: NoLocal plus private ranges (RFC 1918,
// unique local IPv6, carrier-grade NAT including 100.100.100.200, and
// benchmarking). The sandbox reaches only the public internet.
func PublicOnly(a netip.Addr) (bool, string) {
	if ok, why := NoLocal(a); !ok {
		return false, why
	}
	a = a.Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	if a.IsPrivate() || cgnat.Contains(a) || bench.Contains(a) {
		return false, "private address"
	}
	return true, ""
}
