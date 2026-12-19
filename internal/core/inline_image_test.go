package core

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/websearch"
)

func TestImageSearchFetchReplaysTypedRef(t *testing.T) {
	var raster bytes.Buffer
	if err := png.Encode(&raster, image.NewGray(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			if r.URL.Query().Get("categories") != "images" || r.URL.Query().Get("format") != "json" {
				http.Error(w, "not an image search", http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"results":[{"url":"https://example.test/source","title":"Fixture","thumbnail_src":"https://%s/preview"}]}`, r.Host)
		case "/preview":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(raster.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	client := fixture.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	provider, err := websearch.NewSearXNG(fixture.URL+"/search", client)
	if err != nil {
		t.Fatal(err)
	}
	st, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(tc("search", "web_search", map[string]any{"query": "fixture", "images": true})),
		call(tc("read", "web_read", map[string]any{"url": fixture.URL + "/preview", "image": true, "alt": "Synthetic thumbnail"})),
		say("Here is the source."),
	}}
	data := t.TempDir()
	opt := Options{Node: "desk", AgentDir: data, Artifacts: st, Decider: decider(allowAll),
		Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil },
		Tools:  tools.Config{Web: tools.WebConfig{Search: provider, Client: client, AllowLocal: []string{"127.0.0.1"}}}}
	a, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	info := startWait(t, a, NewSession{Prompt: "find an image fixture", Mode: ModeChat, Grants: []string{"web_search", "web_read"}})
	if out := lastTool(sc.reqs[1]); !strings.Contains(out, "/preview") || !strings.Contains(out, "example.test/source") {
		t.Fatalf("search: %q", out)
	}
	if out := lastTool(sc.reqs[2]); !strings.Contains(out, "Image attached in chat") || strings.Contains(out, "iVBOR") {
		t.Fatalf("attach: %q", out)
	}
	find := func(c *Agent) ArtifactRef {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		evs, err := c.Events(ctx, info.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for ev := range evs {
			if ev.Type == EvArtifact && ev.Artifact.Kind == "image" {
				return *ev.Artifact
			}
			if ev.Type == EvDone {
				break
			}
		}
		t.Fatal("typed preview missing")
		return ArtifactRef{}
	}
	ref := find(a)
	meta, content, err := st.Content(ref.ID, ref.Rev)
	if err != nil || meta.Session != string(info.ID) || meta.Turn <= 0 || ref.Title != "Synthetic thumbnail" {
		t.Fatalf("scope: %+v %+v %v", ref, meta, err)
	}
	raw, err := artifact.ImageBytes(content)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dy() != 3 {
		t.Fatalf("raster: %v", err)
	}
	a.Close()
	reopened, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	if after := find(reopened); after != ref {
		t.Fatalf("replay: %+v != %+v", after, ref)
	}
}
