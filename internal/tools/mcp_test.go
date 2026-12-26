package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/mcp"
)

func TestMCPToolIsExternalUnlessMarkedReadOnly(t *testing.T) {
	started := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.Unmarshal(b, &m)
		result := map[string]string{
			"initialize": `{"protocolVersion":"2025-06-18"}`,
			"tools/list": `{"tools":[{"name":"look","annotations":{"readOnlyHint":true}},{"name":"send"}]}`,
			"tools/call": `{"content":[{"type":"text","text":"ok"}]}`,
		}[m.Method]
		if m.Method == "initialize" {
			started++
		}
		if result == "" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, m.ID, result)
	}))
	defer srv.Close()
	set := NewSet(Config{AgentDir: "/a", MCP: mcp.New(mcp.Server{Name: "notes", URL: srv.URL})})
	tool := set.Lookup("mcp", false)
	if tool == nil || NewSet(Config{AgentDir: "/a"}).Lookup("mcp", false) != nil {
		t.Fatal("offered without a server, or not with one")
	}
	prep := func(args string) *Prepared {
		t.Helper()
		p, err := tool.Prepare(nil, args)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := prep(`{"server":"notes","tool":"look"}`); p.Effect != EffectExternal || p.Rule.Tool != "fetch" || started != 0 {
		t.Fatal("an unknown tool counted as a read, or the server started early", p.Effect, started)
	}
	if out := prep(`{"server":"notes"}`).Run(t.Context()); out.IsError || !out.Taints || !strings.Contains(out.Output, "send") {
		t.Fatal(out)
	}
	if prep(`{"server":"notes","tool":"look"}`).Effect != EffectRead || prep(`{"server":"notes","tool":"send"}`).Effect != EffectExternal {
		t.Fatal("effects")
	}
	if out := prep(`{"server":"notes","tool":"send","arguments":{"a":1}}`).Run(t.Context()); out.Output != "ok" || !out.Taints {
		t.Fatal(out)
	}
	if _, err := tool.Prepare(nil, `{"server":"other"}`); err == nil {
		t.Fatal("unknown server")
	}
}
