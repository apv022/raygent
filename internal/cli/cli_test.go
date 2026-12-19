package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

func run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, Env{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb})
	return code, out.String(), errb.String()
}

func TestInitThenAsk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-testkey-0123456789" {
			http.Error(w, "no auth", 401)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range []string{
			`{"choices":[{"delta":{"content":"hi "}}]}`,
			`{"choices":[{"delta":{"content":"there"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":2}}`,
			`[DONE]`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	flags := []string{"--agent-dir", filepath.Join(dir, "agent"), "--config-dir", filepath.Join(dir, "cfg"), "--node", "test"}
	code, out, errs := run(t, "", append(flags, "init")...)
	if code != 0 {
		t.Fatalf("init failed: %s", errs)
	}
	if !strings.Contains(out, "secrets.toml") {
		t.Fatalf("init output: %s", out)
	}

	cfg := filepath.Join(dir, "agent", "config.toml")
	appendFile(t, cfg, fmt.Sprintf("\n[models.main]\nbase_url = %q\nmodel = \"m\"\nkey = \"test\"\n\n[prices.m]\ninput = 1.0\noutput = 2.0\n", srv.URL))
	appendFile(t, filepath.Join(dir, "cfg", "secrets.toml"), "test = \"sk-testkey-0123456789\"\n")

	code, out, errs = run(t, "", append(flags, "ask", "hello")...)
	if code != 0 {
		t.Fatalf("ask failed (%d): %s", code, errs)
	}
	if out != "hi there\n" {
		t.Fatalf("stdout = %q", out)
	}
	if !strings.Contains(errs, "12 in (unknown cached), 2 out") || !strings.Contains(errs, "$0.0000") {
		t.Fatalf("usage line = %q", errs)
	}
}

func TestAskWithoutPrompt(t *testing.T) {
	if code, _, _ := run(t, "", "--agent-dir", t.TempDir(), "--node", "test", "ask"); code != exitUsage {
		t.Fatalf("code = %d", code)
	}
}

func TestUnknownCommand(t *testing.T) {
	if code, _, _ := run(t, "", "frobnicate"); code != exitUsage {
		t.Fatalf("code = %d", code)
	}
}

func TestCost(t *testing.T) {
	cached := 1_000_000
	cachedPrice := 0.1
	p := config.Price{Input: 1, CachedInput: &cachedPrice, Output: 4}
	got := Cost(p, llm.Usage{Input: 2_000_000, Output: 1_000_000, Cached: &cached})
	if want := 0.1 + 1 + 4; got != want {
		t.Fatalf("cost = %v, want %v", got, want)
	}
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.WriteString(f, s); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateIsExplicitAndLocal(t *testing.T) {
	code, _, msg := run(t, "", "update", "--peer", "other")
	if code == 0 || !strings.Contains(msg, "usage: raygent update") {
		t.Fatal(code, msg)
	}
}
