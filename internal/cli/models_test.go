package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

// provider is a synthetic OpenAI-compatible endpoint that records the keys it was sent and
// fails any request other than GET /models (discovery must never make an inference call).
type provider struct {
	*httptest.Server
	mu    sync.Mutex
	keys  []string
	other int
}

func newProvider(t *testing.T, wantKey string, delay time.Duration, status int, ids ...string) *provider {
	p := &provider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/models") {
			p.other++
		}
		p.keys = append(p.keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		p.mu.Unlock()
		time.Sleep(delay)
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if wantKey != "" && r.Header.Get("Authorization") != "Bearer "+wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		out := map[string]any{"data": []map[string]string{}}
		for _, id := range ids {
			out["data"] = append(out["data"].([]map[string]string), map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.keys...)
}

func testPaths(t *testing.T) config.Paths {
	dir := t.TempDir()
	return config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/config", StateDir: dir + "/state", Node: "test"}
}

func TestListModelsForEachEndpointWithItsOwnKey(t *testing.T) {
	a := newProvider(t, "key-a", 0, 0, "alpha-2", "alpha-1")
	b := newProvider(t, "", 0, 0, "beta-1", "beta-2", "beta-3")
	custom := newProvider(t, "typed-key", 0, 0, "custom-model")
	p := testPaths(t)
	if err := SetupRole(p, config.RoleMain, a.URL+"/v1", "alpha-1", "key-a"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	got, err := ListModelsFor(ctx, p, config.RoleMain, a.URL+"/v1/", "")
	if err != nil || strings.Join(got, ",") != "alpha-1,alpha-2" {
		t.Fatalf("saved endpoint: %v %v", got, err)
	}
	// The cheap role picks provider B: its own catalog, and the main key is not sent there.
	got, err = ListModelsFor(ctx, p, config.RoleCheap, b.URL+"/v1", "")
	if err != nil || strings.Join(got, ",") != "beta-1,beta-2,beta-3" {
		t.Fatalf("other provider: %v %v", got, err)
	}
	for _, k := range b.sent() {
		if k != "" {
			t.Fatalf("provider B was sent a key %q", k)
		}
	}
	// A custom endpoint with a key typed for it.
	got, err = ListModelsFor(ctx, p, config.RoleMain, custom.URL+"/v1", "typed-key")
	if err != nil || strings.Join(got, ",") != "custom-model" {
		t.Fatalf("custom endpoint: %v %v", got, err)
	}
	// Without the typed key the custom endpoint refuses: the saved key of A is never tried.
	_, err = ListModelsFor(ctx, p, config.RoleMain, custom.URL+"/v1", "")
	if !errors.Is(err, llm.ErrListAuth) {
		t.Fatalf("custom without key: %v", err)
	}
	for _, k := range custom.sent() {
		if k == "key-a" {
			t.Fatal("the saved key went to a different endpoint")
		}
	}
	for _, pr := range []*provider{a, b, custom} {
		if pr.other != 0 {
			t.Fatal("discovery made a request other than GET /models")
		}
	}
}

func TestListModelsForFailures(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	if _, err := ListModelsFor(ctx, p, config.RoleMain, newProvider(t, "", 0, http.StatusUnauthorized).URL, "wrong"); !errors.Is(err, llm.ErrListAuth) {
		t.Fatalf("401: %v", err)
	}
	if _, err := ListModelsFor(ctx, p, config.RoleMain, newProvider(t, "", 0, http.StatusNotFound).URL, ""); !errors.Is(err, llm.ErrListUnsupported) {
		t.Fatalf("404: %v", err)
	}
	got, err := ListModelsFor(ctx, p, config.RoleMain, newProvider(t, "", 0, 0).URL, "")
	if err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	if _, err := ListModelsFor(ctx, p, config.RoleMain, "ftp://example.invalid", ""); err == nil {
		t.Fatal("a non-HTTP endpoint was accepted")
	}
	if _, err := ListModelsFor(ctx, p, config.RoleMain, newProvider(t, "", 0, http.StatusInternalServerError).URL, ""); err == nil {
		t.Fatal("a 500 was not an error")
	}
	// Nothing was saved by listing.
	if _, ok := ModelOf(p, config.RoleMain); ok {
		t.Fatal("listing saved a model")
	}
}

// Two requests in flight for different endpoints (the role switched providers mid-request):
// each answer is that endpoint's own catalog, so the UI can drop the stale one by its tag.
func TestListModelsForConcurrentSwitch(t *testing.T) {
	slow := newProvider(t, "", 300*time.Millisecond, 0, "slow-1")
	fast := newProvider(t, "", 0, 0, "fast-1")
	p := testPaths(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var slowGot, fastGot []string
	wg.Add(2)
	go func() { defer wg.Done(); slowGot, _ = ListModelsFor(ctx, p, config.RoleMain, slow.URL, "") }()
	time.Sleep(20 * time.Millisecond)
	go func() { defer wg.Done(); fastGot, _ = ListModelsFor(ctx, p, config.RoleMain, fast.URL, "") }()
	wg.Wait()
	if strings.Join(slowGot, ",") != "slow-1" || strings.Join(fastGot, ",") != "fast-1" {
		t.Fatalf("slow %v, fast %v", slowGot, fastGot)
	}
}
