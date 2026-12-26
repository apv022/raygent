package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/config"
)

const liveURL = "https://api.openai.com/v1/live/sessions"

// CreateLive exchanges a microphone-only offer. Never accept a URL, secret,
// model, instructions or tools from the caller. No redirects or SDK retries.
func CreateLive(ctx context.Context, p config.Paths, offer string) (string, error) {
	return createLive(ctx, p, offer, nil)
}

func createLive(ctx context.Context, p config.Paths, offer string, transport http.RoundTripper) (string, error) {
	setup := errors.New("Set this device's main model to the official OpenAI v1 endpoint with an API key and unlock its vault.")
	l, err := load(globals{paths: p}, Env{Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		return "", setup
	}
	m, ok := l.cfg.Models[config.RoleMain]
	if !ok || m.Provider != "" || !officialBase(m.BaseURL) {
		return "", setup
	}
	c, _, err := l.client(config.RoleMain)
	if err != nil || strings.TrimSpace(c.APIKey) == "" {
		return "", setup
	}
	body, _ := json.Marshal(map[string]any{
		"session": map[string]any{"model": "gpt-live-1.2", "store": false, "delegation": map[string]string{"type": "client"},
			"instructions": "You are Raygent's voice interface. Be concise. Delegate project, file and shell work to Raygent. It requires on-screen owner review and approval. You cannot approve, run or cancel work yourself. Never claim a task started or succeeded without a Raygent update. Interruptions do not cancel work. Refer to Coder for outputs and verification."},
		"transport": map[string]string{"type": "webrtc", "sdp": offer},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, liveURL, bytes.NewReader(body))
	failed := errors.New("OpenAI Live setup failed. Check Live access, connectivity and credits. No automatic retry.")
	if err != nil {
		return "", failed
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", failed
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "", errors.New("OpenAI rejected the main key or Live permission.")
	}
	if resp.StatusCode/100 != 2 {
		return "", failed
	}
	var answer struct {
		Transport struct {
			SDP string `json:"sdp"`
		} `json:"transport"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&answer) != nil || !strings.HasPrefix(answer.Transport.SDP, "v=0") || strings.Contains(answer.Transport.SDP, c.APIKey) {
		return "", failed
	}
	return answer.Transport.SDP, nil
}
