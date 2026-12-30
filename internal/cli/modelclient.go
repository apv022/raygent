package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

// windows knows how much context each model takes: the config, then what the endpoint itself
// said (in its model list or in an overflow error), then the built-in table. The endpoint is
// asked in the background, once a conversation with a model that is in no table has grown.
type windows struct {
	mu    sync.Mutex
	known map[string]int // scope and model → tokens
	asked map[string]time.Time
}

func (w *windows) learn(scope, model string, n int) {
	if n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.known == nil {
		w.known = map[string]int{}
	}
	w.known[scope+"\x00"+model] = n
}

// of is the window of model at mc's endpoint, 0 when unknown so far.
func (w *windows) of(scope string, mc config.ModelConfig, model string) int {
	if mc.ContextWindow > 0 && model == mc.Model {
		return mc.ContextWindow
	}
	w.mu.Lock()
	n := w.known[scope+"\x00"+model]
	w.mu.Unlock()
	if n > 0 {
		return n
	}
	if mc.Provider == config.ProviderChatGPT {
		return llm.PlanContextWindow(model)
	}
	return llm.ContextWindow(model)
}

// ask runs find in the background to learn the windows at scope, at most once in ten minutes.
func (w *windows) ask(scope string, find func(context.Context) map[string]int) {
	w.mu.Lock()
	if time.Since(w.asked[scope]) < 10*time.Minute {
		w.mu.Unlock()
		return
	}
	if w.asked == nil {
		w.asked = map[string]time.Time{}
	}
	w.asked[scope] = time.Now()
	w.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for m, n := range find(ctx) {
			w.learn(scope, m, n)
		}
	}()
}

// askWindows reads the windows an endpoint advertises. The usual list has none for local
// servers, which say it in places of their own: only the size a model was loaded with counts,
// not the largest it could have.
func askWindows(ctx context.Context, c llm.Client, mc config.ModelConfig, key, model string) map[string]int {
	out := map[string]int{}
	if list, err := catalogOf(ctx, c, mc); err == nil {
		for _, m := range list {
			if m.Window > 0 {
				out[m.ID] = m.Window
			}
		}
	}
	u, err := url.Parse(mc.BaseURL)
	if err != nil || mc.Native() || !onOwnNetwork(mc) {
		return out
	}
	root := u.Scheme + "://" + u.Host
	get := func(path string, v any) bool {
		return llm.GetModels(ctx, nil, root+path, func(r *http.Request) {
			if key != "" {
				r.Header.Set("Authorization", "Bearer "+key)
			}
		}, v) == nil
	}
	var props struct { // llama.cpp
		Settings struct {
			N int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if get("/props", &props) && props.Settings.N > 0 {
		out[model] = props.Settings.N
		return out
	}
	var ps struct { // Ollama, for models in memory
		Models []struct {
			Name string `json:"name"`
			N    int    `json:"context_length"`
		} `json:"models"`
	}
	if get("/api/ps", &ps) {
		for _, m := range ps.Models {
			if m.N > 0 {
				out[m.Name] = m.N
				out[strings.TrimSuffix(m.Name, ":latest")] = m.N
			}
		}
	}
	var lm struct { // LM Studio
		Data []struct {
			ID     string `json:"id"`
			Loaded int    `json:"loaded_context_length"`
		} `json:"data"`
	}
	if get("/api/v0/models", &lm) {
		for _, m := range lm.Data {
			if m.Loaded > 0 {
				out[m.ID] = m.Loaded
			}
		}
	}
	return out
}

// onOwnNetwork reports whether mc's model runs on the owner's own machines.
func onOwnNetwork(mc config.ModelConfig) bool {
	u, err := url.Parse(mc.BaseURL)
	return err == nil && u.Host != "" && llm.LocalHost(u.Hostname())
}

// roleClient is a role's client with what this process adds: it learns the window an overflow
// error names, and hands main's calls to the configured fallback while its provider is down.
type roleClient struct {
	llm.Client
	learn    func(model string, tokens int)
	grown    func(model string)                             // a conversation reached a size where its model's window matters
	fallback func() (llm.Client, config.ModelConfig, error) // nil: none
	log      *slog.Logger

	mu    sync.Mutex
	until time.Time // the provider was down; go straight to the fallback until then
}

// fallbackFor is how long calls go straight to the fallback before main is tried again.
const fallbackFor = 2 * time.Minute

func (c *roleClient) AllowsReasoningEffort(model, effort string) bool {
	if a, ok := c.Client.(interface{ AllowsReasoningEffort(string, string) bool }); ok {
		return a.AllowsReasoningEffort(model, effort)
	}
	return true
}

func (c *roleClient) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	// A picture may never follow a fallback route, even during an outage.
	for _, m := range req.Messages {
		if m.ImageURL != "" {
			if c.PictureScope(req.Model) == "" {
				return nil, errors.New("unsupported image model")
			}
			return c.Client.Stream(ctx, req, onEvent)
		}
	}
	c.mu.Lock()
	down := c.fallback != nil && time.Now().Before(c.until)
	c.mu.Unlock()
	output := false
	emit := func(e llm.Event) {
		output = output || e.Kind != llm.EventRetry
		if onEvent != nil {
			onEvent(e)
		}
	}
	var err error
	if !down {
		var resp *llm.Response
		if resp, err = c.Client.Stream(ctx, req, emit); err == nil {
			if resp.Usage != nil && resp.Usage.Input >= 3000 {
				c.grown(req.Model)
			}
			return resp, nil
		}
		var e *llm.Error
		if errors.As(err, &e) && e.Kind == llm.ErrOverflow {
			c.learn(req.Model, e.Limit)
		}
		// Down means unreachable or failing before it said anything. A rate limit (429), a used-up
		// plan, a refusal and a wrong key are not that, and stay with this model.
		if c.fallback == nil || output || ctx.Err() != nil || e == nil || e.Kind != llm.ErrRetry || e.Status == http.StatusTooManyRequests {
			return nil, err
		}
		c.mu.Lock()
		c.until = time.Now().Add(fallbackFor)
		c.mu.Unlock()
	}
	fc, mc, ferr := c.fallback()
	if ferr != nil {
		if err == nil {
			err = ferr
		}
		return nil, err
	}
	if !down {
		c.log.Warn("the main model's provider is down; using the configured fallback", "model", mc.Model, "err", err)
		emit(llm.Event{Kind: llm.EventRetry, Text: fmt.Sprintf("%s is not answering. %s, the configured fallback, continues.", req.Model, mc.Model)})
	}
	spare := req
	spare.Model, spare.ReasoningEffort, spare.MaxTokens = mc.Model, "", mc.MaxTokens
	resp, ferr := fc.Stream(ctx, spare, emit)
	if ferr != nil {
		if err != nil {
			return nil, err
		}
		// The fallback cannot take this conversation: its key, its window, the request. That says
		// nothing about the main model, which may be back by now.
		c.mu.Lock()
		c.until = time.Time{}
		c.mu.Unlock()
		if llm.KindOf(ferr) == llm.ErrRetry || output || ctx.Err() != nil {
			return nil, ferr
		}
		return c.Client.Stream(ctx, req, onEvent)
	}
	resp.Model = mc.Model
	return resp, nil
}

func (c *roleClient) PictureScope(model string) string {
	if v, ok := c.Client.(interface{ PictureScope(string) string }); ok {
		return v.PictureScope(model)
	}
	return ""
}
