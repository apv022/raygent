package sollink

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A saved registration from before "dial" is registered again (so the phone/laptop link
// works); a current one is reused without calling sol.
func TestConnectRegistersAgainWithoutDial(t *testing.T) {
	scopes := map[string][]string{"old": {"actions", "inbox", "people"}, "new": {"actions", "inbox", "people", "dial"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sc, ok := scopes[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if r.URL.Path != "/v1/whoami" || !ok {
			http.Error(w, `{"code":"unauthorized"}`, 401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"app": map[string]any{"id": "raygent-terminal", "scopes": sc}})
	}))
	defer srv.Close()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "sol")
	script := "#!/bin/sh\ncat > " + filepath.Join(dir, "stdin") + "\necho x >> " + calls +
		"\necho '{\"id\":\"raygent-terminal\",\"token\":\"new\",\"api\":\"" + srv.URL + "\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	cfg := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(cfg, 0o700)
	_ = os.WriteFile(filepath.Join(cfg, "sol-link.json"), []byte(`{"api":"`+srv.URL+`","token":"old"}`), 0o600)

	if _, err := Connect(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "x") != 1 {
		t.Fatalf("sol app connect ran %d times, want 1", strings.Count(string(b), "x"))
	}
	if in, _ := os.ReadFile(filepath.Join(dir, "stdin")); !strings.Contains(string(in), `"dial"`) {
		t.Fatalf("registration without dial: %s", in)
	}
	if _, err := Connect(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "x") != 1 {
		t.Fatal("a current registration was made again")
	}
}
