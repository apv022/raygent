// Command raygent-mockllm is a scripted OpenAI-compatible model for end-to-end tests of the
// real agent (no paid calls, no real key). It answers POST /v1/chat/completions with a fixed
// script chosen by words in the latest prompt, streams tool calls the way OpenAI does, and
// counts every request. It never reads or logs the Authorization header.
//
//	go run ./cmd/raygent-mockllm -listen 127.0.0.1:18160          # serve
//	go run ./cmd/raygent-mockllm -fixture /tmp/raygent-fixture    # make the fixture repo, exit
//
// Scripts (Coder sessions, which offer tools):
//
//	"smoke"     list ., read README.md, edit README.md (status: draft → status: checked),
//	            run `sh test.sh`, then answer
//	"approval"  write APPROVAL_GATE.txt (gate it with a confirm rule; see TASKS.md)
//	"long"      run `sleep 300` (to cancel)
//	"marker"    run `touch LOCAL_MARKER` (must never appear when the chosen runner is offline)
//	anything else: one plain answer
//
// Alfred-parity scripts (alfred.go), for Chat sessions with grants: "websearch", "inject",
// "addtask", "addevent", "runpy", "bibtex", "csv to table", "widen".
//
// In Chat (no tools offered), "try shell" makes the model call shell anyway; the core must
// refuse it. GET /calls answers {"chat_completions": n, "by_script": {...}}.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []any           `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
}

type request struct {
	Messages []message `json:"messages"`
	Tools    []any     `json:"tools"`
}

func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

type call struct {
	tool string
	args map[string]any
}

var scripts = map[string][]call{
	"smoke": {
		{"list", map[string]any{"path": "."}},
		{"read", map[string]any{"path": "README.md"}},
		{"edit", map[string]any{"path": "README.md", "old": "status: draft", "new": "status: checked"}},
		{"shell", map[string]any{"command": "sh test.sh"}},
	},
	"approval": {{"write", map[string]any{"path": "APPROVAL_GATE.txt", "content": "approved by the owner\n"}}},
	"long":     {{"shell", map[string]any{"command": "sleep 300", "timeout": 600}}},
	"marker":   {{"shell", map[string]any{"command": "touch LOCAL_MARKER"}}},
}

type server struct {
	mu    sync.Mutex
	total int
	by    map[string]int
}

func (s *server) completions(w http.ResponseWriter, r *http.Request) {
	var req request
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	last, steps := -1, 0
	for i, m := range req.Messages {
		if m.Role == "user" {
			last, steps = i, 0
		} else if m.Role == "assistant" && last >= 0 {
			steps++
		}
	}
	prompt := ""
	if last >= 0 {
		prompt = strings.ToLower(text(req.Messages[last].Content))
	}
	name := "plain"
	for k := range scripts {
		if strings.Contains(prompt, k) {
			name = k
		}
	}
	tools := len(req.Tools) > 0
	var ac *call
	alfredAnswer := ""
	if an, c, a, ok := alfred(req, last, steps); ok {
		name, ac, alfredAnswer = an, c, a
	} else if !tools {
		name = "chat"
		if strings.Contains(prompt, "try shell") {
			name = "chat-shell"
		}
	}
	s.mu.Lock()
	s.total++
	s.by[name]++
	n := s.total
	s.mu.Unlock()
	log.Printf("request %d: script %s, step %d, tools offered %v", n, name, steps, tools)

	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	toolCall := func(c call) {
		args, _ := json.Marshal(c.args)
		send(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{
			map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", n), "type": "function", "function": map[string]any{"name": c.tool, "arguments": string(args)}}}}}}})
		send(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}})
	}
	answer := func(t string) {
		send(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": t}}}})
		send(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
	}
	switch {
	case ac != nil:
		toolCall(*ac)
	case alfredAnswer != "":
		answer(alfredAnswer)
	case name == "chat-shell" && steps == 0:
		toolCall(call{"shell", map[string]any{"command": "touch CHAT_MARKER"}})
	case name == "chat-shell", name == "chat":
		answer("Scripted chat reply from the mock model. Chat has no shell or files.")
	case steps < len(scripts[name]):
		toolCall(scripts[name][steps])
	case name == "plain":
		answer("Scripted Coder reply from the mock model.")
	default:
		answer(fmt.Sprintf("Done with the %s script (mock model).", name))
	}
	send(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10}})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func fixture(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := map[string]string{
		"README.md":    "# Fixture\n\nA synthetic repository for Raygent's Coder smoke test.\n\nstatus: draft\n",
		"test.sh":      "#!/bin/sh\n# The fixture's tests: the README has a status line.\ngrep -q '^status: ' README.md && echo 'fixture tests: ok'\n",
		"src/main.txt": "nothing to see\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "-m", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v: %s", args, err, out)
		}
	}
	return nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:18160", "address (loopback only)")
	fix := flag.String("fixture", "", "create the synthetic fixture repository in this folder and exit")
	flag.Parse()
	if *fix != "" {
		if err := fixture(*fix); err != nil {
			log.Fatal(err)
		}
		fmt.Println("fixture repository:", *fix)
		return
	}
	s := &server{by: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.completions)
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"mock-coder","object":"model"}]}`)
	})
	mux.HandleFunc("GET /calls", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"chat_completions": s.total, "by_script": s.by})
	})
	log.Printf("mock model on http://%s/v1 (model mock-coder)", *listen)
	log.Fatal(http.ListenAndServe(*listen, mux))
}
