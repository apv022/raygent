// Package mcp is a small client for Model Context Protocol servers: tools the owner configured
// in config.toml ([mcp.<name>]), over stdio or streamable HTTP. Nothing runs until a tool of a
// server is first used. A server that stops fails the calls in flight and is started again by
// the next one; a call is never sent twice.
//
// Only tools are supported. What a server returns is untrusted data.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	protocol    = "2025-06-18"
	startLimit  = 45 * time.Second
	callLimit   = 10 * time.Minute
	maxMessage  = 8 << 20
	maxTools    = 200
	restartGap  = 5 * time.Second // after a crash, so a broken server cannot spin
	errStopText = "the server stopped during the call; whether it took effect is unknown"
)

// Server is one configured server: a command, or a URL.
type Server struct {
	Name    string
	Command string
	Args    []string
	Env     []string // NAME=value, added to a minimal environment
	URL     string
	Token   string       // sent as a bearer token to URL
	HTTP    *http.Client // tests; nil means a plain client
}

// Tool is a tool of a server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations struct {
		ReadOnly bool `json:"readOnlyHint,omitempty"`
	} `json:"annotations,omitzero"`
}

// Manager holds the configured servers. It is safe for concurrent use.
type Manager struct {
	servers []*server
}

type server struct {
	Server
	mu    sync.Mutex // guards conn and starting it
	conn  conn
	died  time.Time
	tmu   sync.Mutex
	tools []Tool
}

// conn is a live connection to a server.
type conn interface {
	// call sends one request and waits for its answer.
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	notify(ctx context.Context, method string) error
	alive() bool
	close()
}

// New returns a manager for servers, none of them started.
func New(servers ...Server) *Manager {
	m := &Manager{}
	for _, s := range servers {
		m.servers = append(m.servers, &server{Server: s})
	}
	slices.SortFunc(m.servers, func(a, b *server) int { return strings.Compare(a.Name, b.Name) })
	return m
}

// Names lists the servers.
func (m *Manager) Names() []string {
	var out []string
	if m != nil {
		for _, s := range m.servers {
			out = append(out, s.Name)
		}
	}
	return out
}

// Close stops every running server.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	for _, s := range m.servers {
		s.mu.Lock()
		if s.conn != nil {
			s.conn.close()
			s.conn = nil
		}
		s.mu.Unlock()
	}
}

func (m *Manager) find(name string) (*server, error) {
	for _, s := range m.servers {
		if s.Name == name {
			return s, nil
		}
	}
	return nil, fmt.Errorf("no MCP server %q (configured: %s)", name, strings.Join(m.Names(), ", "))
}

// open returns the live connection, starting the server when needed.
func (s *server) open(ctx context.Context) (conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil && s.conn.alive() {
		return s.conn, nil
	}
	if s.conn != nil {
		s.conn.close()
		s.conn, s.died = nil, time.Now()
	}
	if wait := restartGap - time.Since(s.died); !s.died.IsZero() && wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	var c conn
	var err error
	if s.Command != "" {
		c, err = startStdio(s.Server)
	} else {
		c = &httpConn{Server: s.Server}
	}
	if err == nil {
		var raw json.RawMessage
		raw, err = c.call(ctx, "initialize", map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{},
			"clientInfo": map[string]string{"name": "raygent", "version": "1"}})
		if err == nil {
			var hello struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(raw, &hello)
			if h, ok := c.(*httpConn); ok && hello.ProtocolVersion != "" {
				h.version = hello.ProtocolVersion
			}
			err = c.notify(ctx, "notifications/initialized")
		}
		if err != nil {
			c.close()
		}
	}
	if err != nil {
		s.died = time.Now()
		return nil, fmt.Errorf("MCP server %s did not start: %w", s.Name, err)
	}
	s.conn = c
	return c, nil
}

// Tools asks a server for its tools.
func (m *Manager) Tools(ctx context.Context, name string) ([]Tool, error) {
	s, err := m.find(name)
	if err != nil {
		return nil, err
	}
	c, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	var out []Tool
	cursor := ""
	for range 20 {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		ctx, cancel := context.WithTimeout(ctx, startLimit)
		raw, err := c.call(ctx, "tools/list", params)
		cancel()
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, errors.New("the server's tool list is not valid")
		}
		out = append(out, page.Tools...)
		if cursor = page.NextCursor; cursor == "" || len(out) >= maxTools {
			break
		}
	}
	out = out[:min(len(out), maxTools)]
	s.tmu.Lock()
	s.tools = out
	s.tmu.Unlock()
	return out, nil
}

// ReadOnly reports whether the server marked a tool as reading only. Unknown is false, also
// before the list was read.
func (m *Manager) ReadOnly(name, tool string) bool {
	s, err := m.find(name)
	if err != nil {
		return false
	}
	s.tmu.Lock()
	defer s.tmu.Unlock()
	i := slices.IndexFunc(s.tools, func(t Tool) bool { return t.Name == tool })
	return i >= 0 && s.tools[i].Annotations.ReadOnly
}

// Host is the host a server is reached at, empty for a local command.
func (m *Manager) Host(name string) string {
	s, err := m.find(name)
	if err != nil || s.URL == "" {
		return ""
	}
	req, err := http.NewRequest(http.MethodPost, s.URL, nil)
	if err != nil {
		return ""
	}
	return req.URL.Hostname()
}

// Known reports whether name is configured.
func (m *Manager) Known(name string) error { _, err := m.find(name); return err }

// Call runs one tool. failed is the server's own report that the tool did not work.
func (m *Manager) Call(ctx context.Context, name, tool string, args json.RawMessage) (text string, failed bool, err error) {
	s, err := m.find(name)
	if err != nil {
		return "", false, err
	}
	c, err := s.open(ctx)
	if err != nil {
		return "", false, err
	}
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage("{}")
	}
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return "", false, err
	}
	var res struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MimeType string `json:"mimeType"`
			URI      string `json:"uri"`
			Name     string `json:"name"`
			Resource struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, errors.New("the server's answer is not valid")
	}
	var parts []string
	for _, p := range res.Content {
		switch {
		case p.Type == "text":
			parts = append(parts, p.Text)
		case p.Type == "resource" && p.Resource.Text != "":
			parts = append(parts, p.Resource.URI+"\n"+p.Resource.Text)
		case p.Type == "resource_link":
			parts = append(parts, strings.TrimSpace(p.Name+" "+p.URI))
		default:
			parts = append(parts, strings.TrimSpace("["+p.Type+" "+p.MimeType)+", not shown]")
		}
	}
	if len(parts) == 0 && len(res.Structured) > 0 {
		parts = append(parts, string(res.Structured))
	}
	return strings.Join(parts, "\n"), res.IsError, nil
}

// ---- JSON-RPC ----

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

// answerServer replies to a request the server makes. Raygent offers it nothing but a ping.
func answerServer(in message) *message {
	if in.Method == "" || len(in.ID) == 0 {
		return nil
	}
	out := &message{JSONRPC: "2.0", ID: in.ID}
	if in.Method == "ping" {
		out.Result = json.RawMessage("{}")
	} else {
		out.Error = &rpcError{Code: -32601, Message: "not supported"}
	}
	return out
}

// ---- stdio ----

type stdioConn struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	stop   context.CancelFunc
	next   atomic.Int64
	wmu    sync.Mutex
	mu     sync.Mutex
	wait   map[string]chan message
	gone   chan struct{}
	stderr tail
}

// tail keeps the last bytes written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	t.b = t.b[max(0, len(t.b)-1500):]
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.b), ""))
}

func startStdio(s Server) (*stdioConn, error) {
	ctx, stop := context.WithCancel(context.Background())
	c := &stdioConn{stop: stop, wait: map[string]chan message{}, gone: make(chan struct{})}
	c.cmd = exec.CommandContext(ctx, s.Command, s.Args...)
	// Never Raygent's own environment: it may name sockets and tokens.
	for _, k := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		if v, ok := os.LookupEnv(k); ok {
			c.cmd.Env = append(c.cmd.Env, k+"="+v)
		}
	}
	c.cmd.Env = append(c.cmd.Env, s.Env...)
	c.cmd.Stderr = &c.stderr
	c.cmd.WaitDelay = 3 * time.Second
	in, err := c.cmd.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		stop()
		return nil, err
	}
	c.in = in
	if err := c.cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	go c.read(out)
	return c, nil
}

func (c *stdioConn) read(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 64<<10), maxMessage)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // a server that prints to stdout; not a message
		}
		if m.Method != "" {
			if r := answerServer(m); r != nil {
				go func() { _ = c.send(r) }()
			}
			continue
		}
		c.mu.Lock()
		ch := c.wait[string(m.ID)]
		delete(c.wait, string(m.ID))
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
	c.stop()
	_, _ = io.Copy(io.Discard, out)
	_ = c.cmd.Wait()
	close(c.gone)
}

func (c *stdioConn) send(m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.in.Write(append(b, '\n'))
	return err
}

func (c *stdioConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := fmt.Sprint(c.next.Add(1))
	ch := make(chan message, 1)
	c.mu.Lock()
	c.wait[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.wait, id); c.mu.Unlock() }()
	if err := c.send(&message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
		return nil, c.lost()
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-c.gone:
		return nil, c.lost()
	case <-ctx.Done():
		go func() {
			_ = c.send(&message{JSONRPC: "2.0", Method: "notifications/cancelled", Params: map[string]any{"requestId": json.RawMessage(id)}})
		}()
		return nil, ctx.Err()
	}
}

func (c *stdioConn) lost() error {
	if s := c.stderr.String(); s != "" {
		return fmt.Errorf("%s. Its last output: %s", errStopText, s)
	}
	return errors.New(errStopText)
}

func (c *stdioConn) notify(_ context.Context, method string) error {
	return c.send(&message{JSONRPC: "2.0", Method: method})
}

func (c *stdioConn) alive() bool {
	select {
	case <-c.gone:
		return false
	default:
		return true
	}
}

func (c *stdioConn) close() {
	_ = c.in.Close() // a server ends when its input does
	select {
	case <-c.gone:
	case <-time.After(2 * time.Second):
		c.stop()
	}
}

// ---- streamable HTTP ----

type httpConn struct {
	Server
	next    atomic.Int64
	mu      sync.Mutex
	session string
	version string
	ended   bool
}

func (c *httpConn) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	// A redirect could carry the token to another host.
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c *httpConn) post(ctx context.Context, m *message) (*http.Response, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	c.mu.Lock()
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	if c.version != "" {
		req.Header.Set("MCP-Protocol-Version", c.version)
	}
	c.mu.Unlock()
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
		c.mu.Lock()
		c.session = id
		c.mu.Unlock()
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			c.mu.Lock()
			c.ended = c.session != "" // the session expired: the next call starts a new one
			c.mu.Unlock()
		}
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("the server answered %s %s", resp.Status, strings.TrimSpace(strings.ToValidUTF8(string(text), "")))
	}
	return resp, nil
}

func (c *httpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := fmt.Sprint(c.next.Add(1))
	resp, err := c.post(ctx, &message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, maxMessage)
	done := func(m message) (json.RawMessage, error) {
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		var m message
		if err := json.NewDecoder(body).Decode(&m); err != nil {
			return nil, errors.New("the server's answer is not valid")
		}
		return done(m)
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), maxMessage)
	var data []string
	for {
		more := sc.Scan()
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "data:"); more && ok {
			data = append(data, strings.TrimPrefix(v, " "))
			continue
		}
		if (!more || line == "") && len(data) > 0 {
			var m message
			if json.Unmarshal([]byte(strings.Join(data, "\n")), &m) == nil {
				if m.Method != "" {
					if r := answerServer(m); r != nil {
						if resp, err := c.post(ctx, r); err == nil {
							resp.Body.Close()
						}
					}
				} else if string(m.ID) == id {
					return done(m)
				}
			}
			data = nil
		}
		if !more {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New(errStopText)
}

func (c *httpConn) notify(ctx context.Context, method string) error {
	resp, err := c.post(ctx, &message{JSONRPC: "2.0", Method: method})
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (c *httpConn) alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.ended
}

func (c *httpConn) close() {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.URL, nil); err == nil {
		req.Header.Set("Mcp-Session-Id", session)
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		if resp, err := c.client().Do(req); err == nil {
			resp.Body.Close()
		}
	}
}
