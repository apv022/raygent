package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/sandbox"
)

// agentDir makes a resolved agent directory with a workspace.
func agentDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"workspace", "rules", "memory"} {
		if err := os.MkdirAll(filepath.Join(d, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tool finds a tool by name in a set.
func tool(t *testing.T, s *Set, name string) Tool {
	t.Helper()
	for _, x := range s.tools {
		if x.Def().Name == name {
			return x
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func run(t *testing.T, s *Set, sess *Session, name string, args any) (Result, *Prepared) {
	t.Helper()
	p, err := tool(t, s, name).Prepare(sess, mustJSON(t, args))
	if err != nil {
		t.Fatalf("%s prepare: %v", name, err)
	}
	return p.Run(context.Background()), p
}

func TestResolvePath(t *testing.T) {
	d := agentDir(t)
	ws := filepath.Join(d, "workspace")
	other := t.TempDir()
	otherR, _ := filepath.EvalSymlinks(other)
	if err := os.Symlink(other, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, want string }{
		{"a.txt", filepath.Join(ws, "a.txt")},
		{"new/dir/a.txt", filepath.Join(ws, "new/dir/a.txt")},
		{"link/x", filepath.Join(otherR, "x")},
		{"link/../y", filepath.Join(filepath.Dir(otherR), "y")}, // ".." of the target, as the kernel sees it
		{"../rules/r.toml", filepath.Join(d, "rules", "r.toml")},
		{filepath.Join(d, "memory", "m.md"), filepath.Join(d, "memory", "m.md")},
	}
	for _, c := range cases {
		got, err := ResolvePath(ws, c.in)
		if err != nil || got != c.want {
			t.Errorf("ResolvePath(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	if err := os.Symlink(filepath.Join(other, "missing"), filepath.Join(ws, "dangling")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePath(ws, "dangling"); err == nil {
		t.Error("a dangling symlink must be refused")
	}
}

func TestFileTools(t *testing.T) {
	d := agentDir(t)
	s := NewSet(Config{AgentDir: d})
	sess := s.NewSession("s1", nil)

	res, p := run(t, s, sess, "write", map[string]any{"path": "notes/a.txt", "content": "one\ntwo\nthree\nfour\n"})
	if res.IsError || p.Rule.Path != filepath.Join(d, "workspace", "notes", "a.txt") || p.Rule.Tool != "write" {
		t.Fatalf("write: %+v %+v", res, p.Rule)
	}
	res, _ = run(t, s, sess, "read", map[string]any{"path": "notes/a.txt", "offset": 2, "limit": 2})
	if res.Output != "two\nthree\n" {
		t.Fatalf("read range: %q", res.Output)
	}
	res, _ = run(t, s, sess, "edit", map[string]any{"path": "notes/a.txt", "old": "three", "new": "3"})
	if res.IsError {
		t.Fatalf("edit: %s", res.Output)
	}
	res, _ = run(t, s, sess, "read", map[string]any{"path": "notes/a.txt"})
	if res.Output != "one\ntwo\n3\nfour\n" {
		t.Fatalf("after edit: %q", res.Output)
	}
	run(t, s, sess, "write", map[string]any{"path": "dup.txt", "content": "x x"})
	if res, _ = run(t, s, sess, "edit", map[string]any{"path": "dup.txt", "old": "x", "new": "y"}); !res.IsError || !strings.Contains(res.Output, "2 times") {
		t.Fatalf("ambiguous edit: %+v", res)
	}
	if res, _ = run(t, s, sess, "edit", map[string]any{"path": "dup.txt", "old": "zz", "new": "y"}); !res.IsError {
		t.Fatalf("missing edit: %+v", res)
	}
}

func TestFloors(t *testing.T) {
	d := agentDir(t)
	secrets := filepath.Join(t.TempDir(), "secrets.toml")
	os.WriteFile(secrets, []byte("[keys]\n"), 0o600)
	s := NewSet(Config{AgentDir: d, SecretsPath: secrets})
	for _, c := range []struct{ tool, path string }{
		{"write", "../rules/x.toml"},
		{"write", "../AGENT.md"},
		{"edit", "../sessions/a/b.log"},
		{"read", secrets},
		{"read", "/run/secrets/raygent"},
	} {
		args := map[string]any{"path": c.path, "content": "x", "old": "a", "new": "b"}
		if c.tool == "read" {
			args = map[string]any{"path": c.path}
		}
		if _, err := tool(t, s, c.tool).Prepare(nil, mustJSON(t, args)); err == nil || !strings.Contains(err.Error(), "hard floor") {
			t.Errorf("%s %s: want hard floor refusal, got %v", c.tool, c.path, err)
		}
	}
}

func TestWriteDoesNotFollowLateSymlink(t *testing.T) {
	d := agentDir(t)
	s := NewSet(Config{AgentDir: d})
	p, err := tool(t, s, "write").Prepare(nil, `{"path":"f.txt","content":"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	// A symlink planted between the decision and the write must not redirect it.
	target := filepath.Join(t.TempDir(), "victim")
	os.Symlink(target, filepath.Join(d, "workspace", "f.txt"))
	if res := p.Run(context.Background()); !res.IsError {
		t.Fatalf("write followed a symlink: %s", res.Output)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("victim was created")
	}
}

// hostRunner runs commands with the host's /bin/sh, mapping the sandbox's
// working directory onto a temp dir. Only for testing the shell tool's plumbing.
type hostRunner struct{ calls []sandbox.Request }

func (h *hostRunner) Run(ctx context.Context, r sandbox.Request) (sandbox.Result, error) {
	h.calls = append(h.calls, r)
	c := exec.CommandContext(ctx, "/bin/sh", "-c", r.Command)
	c.Dir = r.Dir
	out, err := c.CombinedOutput()
	res := sandbox.Result{Output: out}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.ExitCode = ee.ExitCode()
	}
	return res, nil
}

func (h *hostRunner) Status() sandbox.Status { return sandbox.Status{Available: true} }

func TestShellKeepsWorkingDir(t *testing.T) {
	start := t.TempDir()
	os.Mkdir(filepath.Join(start, "sub"), 0o755)
	r := &hostRunner{}
	s := NewSet(Config{AgentDir: agentDir(t), Sandbox: r, ShellDir: start})
	sess := s.NewSession("s1", nil)
	res, _ := run(t, s, sess, "shell", map[string]any{"command": "cd sub && echo hi # comment"})
	if res.Output != "hi\n" || res.IsError {
		t.Fatalf("output %q", res.Output)
	}
	res, _ = run(t, s, sess, "shell", map[string]any{"command": "pwd; exit 3"})
	if !strings.Contains(res.Output, "/sub") || !strings.Contains(res.Output, "[exit code 3]") {
		t.Fatalf("second call: %q", res.Output)
	}
	if r.calls[1].Dir != filepath.Join(start, "sub") || r.calls[1].Session != "s1" {
		t.Fatalf("request: %+v", r.calls[1])
	}
}

func TestShellOfferedOnlyWhenAvailable(t *testing.T) {
	names := func(s *Set) string {
		var n []string
		for _, d := range Defs(s.Available()) {
			n = append(n, d.Name)
		}
		return strings.Join(n, ",")
	}
	if got := names(NewSet(Config{AgentDir: "/a"})); got != "read,list,write,edit,fetch,sol" {
		t.Fatalf("no sandbox: %s", got)
	}
	if got := names(NewSet(Config{AgentDir: "/a", Sandbox: downRunner{}})); strings.Contains(got, "shell") {
		t.Fatalf("unavailable sandbox: %s", got)
	}
	del := func(context.Context, DelegateRequest) (DelegateResult, error) { return DelegateResult{}, nil }
	if got := names(NewSet(Config{AgentDir: "/a", Sandbox: &hostRunner{}, Delegate: del})); got != "shell,read,list,write,edit,fetch,sol,delegate" {
		t.Fatalf("full: %s", got)
	}
}

type downRunner struct{}

func (downRunner) Run(context.Context, sandbox.Request) (sandbox.Result, error) {
	return sandbox.Result{}, errors.New("down")
}
func (downRunner) Status() sandbox.Status { return sandbox.Status{Reason: "no namespaces"} }

func TestFetch(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("fetch sent credentials")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte(strings.Repeat("a", 100)))
	}))
	defer srv.Close()
	client := &http.Client{
		Transport:     srv.Client().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	s := NewSet(Config{AgentDir: "/a", Fetch: FetchConfig{Client: client, MaxBody: 10, DenyHosts: []string{"api.provider.example"}}})

	res, p := run(t, s, nil, "fetch", map[string]any{"url": srv.URL + "/x"})
	if p.Rule.Host != "127.0.0.1" || p.Rule.Scheme != "https" || p.Rule.Method != "GET" || p.Rule.Port == 0 {
		t.Fatalf("rule call %+v", p.Rule)
	}
	if !strings.Contains(res.Output, "HTTP 200") || !strings.Contains(res.Output, "aaaaaaaaaa\n[body cut at 10 bytes]") {
		t.Fatalf("output %q", res.Output)
	}
	res, _ = run(t, s, nil, "fetch", map[string]any{"url": srv.URL + "/redirect"})
	if !strings.Contains(res.Output, "302") || !strings.Contains(res.Output, "Location: https://elsewhere.example/") {
		t.Fatalf("redirect: %q", res.Output)
	}
	for _, bad := range []map[string]any{
		{"url": "http://example.com/"},
		{"url": "https://api.provider.example/v1"},
		{"url": "https://user:pw@example.com/"},
		{"url": "https://example.com/", "method": "DELETE"},
		{"url": "https://example.com/", "body": "x"},
	} {
		if _, err := tool(t, s, "fetch").Prepare(nil, mustJSON(t, bad)); err == nil {
			t.Errorf("%v: want refusal", bad)
		}
	}
}

func TestRefuseLinkLocal(t *testing.T) {
	for addr, bad := range map[string]bool{"169.254.169.254:80": true, "[fe80::1]:443": true, "0.0.0.0:80": true, "93.184.216.34:443": false} {
		if err := refuseLinkLocal("tcp", addr, nil); (err != nil) != bad {
			t.Errorf("%s: err %v", addr, err)
		}
	}
}

func TestSolRunsWithoutShell(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sol")
	// Echo each argument on its own line: a shell would have split or expanded them.
	os.WriteFile(bin, []byte("#!/bin/sh\nfor a in \"$@\"; do echo \"[$a]\"; done\n[ \"$1\" = fail ] && exit 4\nexit 0\n"), 0o755)
	s := NewSet(Config{AgentDir: "/a", SolPath: bin, SolTimeout: 5 * time.Second})
	res, p := run(t, s, nil, "sol", map[string]any{"args": []string{"drive", "ls", "$HOME; rm -rf /"}})
	if strings.Join(p.Rule.Cmd, "|") != "drive|ls|$HOME; rm -rf /" {
		t.Fatalf("rule cmd %v", p.Rule.Cmd)
	}
	if res.Output != "[drive]\n[ls]\n[$HOME; rm -rf /]\n" {
		t.Fatalf("output %q", res.Output)
	}
	if res, _ = run(t, s, nil, "sol", map[string]any{"args": []string{"fail"}}); !res.IsError || !strings.Contains(res.Output, "[exit code 4]") {
		t.Fatalf("fail: %+v", res)
	}
}

func TestDelegateCarriesTaint(t *testing.T) {
	var got DelegateRequest
	s := NewSet(Config{AgentDir: "/a", Delegate: func(_ context.Context, r DelegateRequest) (DelegateResult, error) {
		got = r
		return DelegateResult{Answer: "done", Tainted: true}, nil
	}})
	sess := s.NewSession("p1", func() bool { return true })
	res, p := run(t, s, sess, "delegate", map[string]any{"node": "desktop", "prompt": "run tests"})
	if p.Rule.Node != "desktop" || !got.Tainted || got.Parent != "p1" || res.Output != "done" || !res.Taints {
		t.Fatalf("%+v %+v %+v", p.Rule, got, res)
	}
}

func TestDefsAreStable(t *testing.T) {
	// The definitions sit in the cached prompt prefix; they must not vary between calls.
	a, _ := json.Marshal(Defs(NewSet(Config{AgentDir: "/a"}).Available()))
	b, _ := json.Marshal(Defs(NewSet(Config{AgentDir: "/a"}).Available()))
	if string(a) != string(b) {
		t.Fatal("tool definitions differ between builds")
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := (&listTool{cfg: Config{AgentDir: dir}}).Prepare(&Session{}, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Rule.Tool != "read" || p.Rule.Path != ws {
		t.Fatalf("rule %+v", p.Rule)
	}
	if out := p.Run(context.Background()).Output; out != "a.txt  5\nsub/\n" {
		t.Fatalf("%q", out)
	}
}

// A starting folder is not confinement for an explicitly enabled Coder host shell.
func TestCoderHostFolderBoundary(t *testing.T) {
	home := t.TempDir()
	drive := filepath.Join(home, "SolDrive")
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "sibling"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewSet(Config{AgentDir: agentDir(t), Sandbox: &sandbox.Host{Workspace: drive}, ShellDir: drive})
	res, _ := run(t, s, s.NewSession("coder", nil), "shell", map[string]any{"command": "pwd; cat ../sibling"})
	if res.IsError || !strings.Contains(res.Output, "/SolDrive\nsynthetic") {
		t.Fatalf("%+v", res)
	}
}
