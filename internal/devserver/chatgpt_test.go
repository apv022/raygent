package devserver

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The Settings sign-in end to end against the mock: sign in by following the address as a
// browser would, use the plan for main, a plan refusal kept as the last problem, sign out.
func TestChatGPTSettingsFlow(t *testing.T) {
	_, act := start(t)
	code, st := act("raygent.chatgpt", `{}`)
	if code != 200 || st["signed_in"] != false {
		t.Fatalf("status %d %v", code, st)
	}
	code, out := act("raygent.chatgpt_login", `{}`)
	u, _ := out["url"].(string)
	if code != 200 || !strings.Contains(u, "code_challenge_method=S256") {
		t.Fatalf("login %d %v", code, out)
	}
	if code, again := act("raygent.chatgpt_login", `{}`); code != 200 || again["url"] != u {
		t.Fatalf("a second start while one runs: %v", again)
	}
	resp, err := http.Get(u) // the consent screen redirects to the loopback callback
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Raygent is signed in") {
		t.Fatalf("callback response: status %d, body %q, error %v", resp.StatusCode, body, readErr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, st = act("raygent.chatgpt_wait", `{}`)
		if st["signed_in"] == true || time.Now().After(deadline) {
			break
		}
	}
	if st["signed_in"] != true || st["plan_usage"] != true {
		t.Fatalf("after sign-in: %v", st)
	}
	if code, st = act("raygent.chatgpt_use", `{"model":"gpt-test"}`); code != 200 {
		t.Fatalf("use: %d %v", code, st)
	}
	// The cheap role has no model of its own, so it uses main's: the plan too.
	if r, _ := st["roles"].([]any); len(r) != 2 || r[0] != "main" || r[1] != "cheap" {
		t.Fatalf("roles: %v", st)
	}
	if code, out := act("raygent.chatgpt_use", `{"model":""}`); code != 400 {
		t.Fatalf("use without a model: %d %v", code, out)
	}
	_, st = act("raygent.chatgpt_logout", `{}`)
	if st["signed_in"] != false {
		t.Fatalf("after sign-out: %v", st)
	}
}
