package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/apv022/raygent/internal/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/chatgpt/chatgptmock"
)

// TestChatGPTSignInAndAsk: opt-in provider "chatgpt" against the local mock. Sign in, ask, then
// a plan limit and a revoked sign-in fail clearly: no key, no other model, no token in output.
func TestChatGPTSignInAndAsk(t *testing.T) {
	m := chatgptmock.New()
	defer m.Close()
	dir := t.TempDir()
	flags := []string{"--agent-dir", filepath.Join(dir, "agent"), "--config-dir", filepath.Join(dir, "cfg"), "--node", "test"}
	if code, _, errs := run(t, "", append(flags, "init")...); code != 0 {
		t.Fatal(errs)
	}
	appendFile(t, filepath.Join(dir, "agent", "config.toml"),
		fmt.Sprintf("\n[models.main]\nprovider = \"chatgpt\"\nissuer = %q\nbase_url = %q\nmodel = \"gpt-test\"\n", m.URL, m.URL+"/v1"))

	// Before signing in, asking fails and says how to sign in; nothing reached the API.
	if code, _, errs := run(t, "", append(flags, "ask", "hi")...); code == 0 || !strings.Contains(errs, "not signed in with ChatGPT") {
		t.Fatalf("ask before sign-in: %d %s", code, errs)
	}

	// Sign in: read the address the command prints, and play the browser.
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	var errb strings.Builder
	go func() {
		done <- Run(context.Background(), append(flags, "chatgpt", "login", "--port", "0"), Env{Stdin: strings.NewReader(""), Stdout: pw, Stderr: &errb})
		pw.Close()
	}()
	sc := bufio.NewScanner(pr)
	var out strings.Builder
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		out.WriteString(line + "\n")
		if strings.HasPrefix(line, m.URL) {
			go func() {
				if resp, err := http.Get(line); err == nil {
					resp.Body.Close()
				}
			}()
		}
	}
	select {
	case code := <-done:
		if code != 0 || !strings.Contains(out.String(), "Signed in with ChatGPT as owner@example.test") {
			t.Fatalf("login: %d %s %s", code, out.String(), errb.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("login did not finish")
	}
	tokens := filepath.Join(dir, "cfg", "chatgpt.json")
	if fi, err := os.Stat(tokens); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("tokens file: %v %v", fi, err)
	}
	// Tokens never land in the synced brain.
	var saved struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if b, _ := os.ReadFile(tokens); json.Unmarshal(b, &saved) != nil || saved.AccessToken == "" || saved.RefreshToken == "" {
		t.Fatal("no tokens saved")
	}
	_ = filepath.Walk(filepath.Join(dir, "agent"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), saved.AccessToken) || strings.Contains(string(b), saved.RefreshToken) {
				t.Errorf("%s holds a token", p)
			}
		}
		return nil
	})

	code, outS, errs := run(t, "", append(flags, "ask", "hi")...)
	if code != 0 || outS != "Hello from the plan.\n" {
		t.Fatalf("ask: %d %q %s", code, outS, errs)
	}
	if code, outS, _ := run(t, "", append(flags, "chatgpt", "status")...); code != 0 || !strings.Contains(outS, "plan usage granted") {
		t.Fatalf("status: %s", outS)
	}

	m.Set(func(s *chatgptmock.Server) { s.Quota = true })
	code, _, errs = run(t, "", append(flags, "ask", "hi")...)
	if code == 0 || !strings.Contains(errs, "usage limit is reached") || !strings.Contains(errs, "no paid API or other model") {
		t.Fatalf("quota: %d %s", code, errs)
	}
	m.Set(func(s *chatgptmock.Server) { s.Quota = false })
	m.RevokeAll()
	code, _, errs = run(t, "", append(flags, "ask", "hi")...)
	if code == 0 || !strings.Contains(errs, "sign in again") {
		t.Fatalf("revoked: %d %s", code, errs)
	}
	for _, a := range m.Snapshot().Authorization {
		if tok := strings.TrimPrefix(a, "Bearer "); tok != "" && (strings.Contains(errs, tok) || strings.Contains(out.String(), tok)) {
			t.Fatal("a token was printed")
		}
	}
	for _, b := range m.Snapshot().Responses {
		if b["model"] != "gpt-test" {
			t.Fatalf("another model was called: %v", b["model"])
		}
	}

	if code, outS, errs := run(t, "", append(flags, "chatgpt", "logout")...); code != 0 || !strings.Contains(outS, "Signed out") {
		t.Fatalf("logout: %s %s", outS, errs)
	}
	if _, err := os.Stat(tokens); !os.IsNotExist(err) {
		t.Fatal("tokens kept after logout")
	}
}

func TestChatGPTProviderRefusesAKey(t *testing.T) {
	dir := t.TempDir()
	flags := []string{"--agent-dir", filepath.Join(dir, "agent"), "--config-dir", filepath.Join(dir, "cfg"), "--node", "test"}
	if code, _, errs := run(t, "", append(flags, "init")...); code != 0 {
		t.Fatal(errs)
	}
	appendFile(t, filepath.Join(dir, "agent", "config.toml"), "\n[models.main]\nprovider = \"chatgpt\"\nmodel = \"gpt-test\"\nkey = \"openai\"\n")
	if code, _, errs := run(t, "", append(flags, "ask", "hi")...); code == 0 || !strings.Contains(errs, "not a key") {
		t.Fatalf("a key with provider chatgpt must be refused: %d %s", code, errs)
	}
}

// The built core's sign-in is the one its model calls use, so Settings sees their problems.
func TestBuiltCoreSharesTheChatGPTSignIn(t *testing.T) {
	m := chatgptmock.New()
	defer m.Close()
	dir := t.TempDir()
	p := config.Paths{AgentDir: filepath.Join(dir, "agent"), ConfigDir: filepath.Join(dir, "cfg"), StateDir: filepath.Join(dir, "state"), Node: "n"}
	if err := SetupRoleChatGPTAt(p, config.RoleMain, "gpt-test", m.URL, m.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	b, err := BuildCore(CoreOptions{Paths: p, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Agent.Close()
	if b.ChatGPT == nil || b.ChatGPT.Issuer != m.URL {
		t.Fatalf("built core sign-in: %+v", b.ChatGPT)
	}
}
