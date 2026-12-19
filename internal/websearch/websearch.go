// Package websearch is public web search for the web_search grant, behind a provider-agnostic
// interface. Raygent ships no paid search API: the one provider here speaks the SearXNG JSON
// format (self-hostable, free), and any other engine fits behind Provider. With no provider
// configured, a search fails clearly instead of guessing one.
//
// Results are untrusted: titles and snippets come from the web, and the tool that shows them to
// the model taints the session.
package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Result is one hit.
type Result struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
}

// Provider searches the public web.
type Provider interface {
	// Name says which provider answered, for the result and the UI.
	Name() string
	// Endpoint is where the request goes, for the rules (decided like a fetch to that host).
	Endpoint() *url.URL
	// Search returns at most n results for q.
	Search(ctx context.Context, q string, n int) ([]Result, error)
}

type ImageProvider interface {
	SearchImages(context.Context, string, int) ([]Result, error)
}

// ErrNoProvider is returned when no search provider is configured.
var ErrNoProvider = errors.New("no web search provider is configured (set [web] search_url in config.toml to a SearXNG-compatible endpoint)")

// SearXNG queries a SearXNG-compatible JSON endpoint: GET <base>?q=<q>&format=json answering
// {"results": [{"title", "url", "content"}]}.
type SearXNG struct {
	Base   *url.URL
	Client *http.Client // must not add credentials; the caller's transport decides where it may connect
}

// NewSearXNG checks base and returns the provider.
func NewSearXNG(base string, c *http.Client) (*SearXNG, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("search_url %q is not an http(s) URL", base)
	}
	if u.User != nil {
		return nil, errors.New("search_url must not carry credentials")
	}
	return &SearXNG{Base: u, Client: c}, nil
}

func (s *SearXNG) Name() string       { return "searxng " + s.Base.Host }
func (s *SearXNG) Endpoint() *url.URL { return s.Base }

func (s *SearXNG) Search(ctx context.Context, q string, n int) ([]Result, error) {
	return s.search(ctx, q, n, false)
}

func (s *SearXNG) SearchImages(ctx context.Context, q string, n int) ([]Result, error) {
	return s.search(ctx, q, n, true)
}

func (s *SearXNG) search(ctx context.Context, q string, n int, images bool) ([]Result, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, errors.New("empty query")
	}
	u := *s.Base
	v := u.Query()
	v.Set("q", q)
	v.Set("format", "json")
	if images {
		v.Set("categories", "images")
	}
	u.RawQuery = v.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "raygent")
	req.Header.Set("Accept", "application/json")
	c := s.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search provider answered %s", resp.Status)
	}
	var out struct {
		Results []struct {
			Title     string `json:"title"`
			URL       string `json:"url"`
			Content   string `json:"content"`
			Thumbnail string `json:"thumbnail_src"`
			ImageURL  string `json:"img_src"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("search provider: %w", err)
	}
	var res []Result
	for _, r := range out.Results {
		if r.URL == "" {
			continue
		}
		item := Result{Title: clip(r.Title, 200), URL: r.URL, Snippet: clip(r.Content, 400)}
		if images {
			item.Thumbnail = imageURL(r.Thumbnail)
			if item.Thumbnail == "" {
				item.Thumbnail = imageURL(r.ImageURL)
			}
			if item.Thumbnail == "" {
				continue
			}
		}
		res = append(res, item)
		if len(res) == n {
			break
		}
	}
	return res, nil
}

func imageURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(raw) > 2048 {
		return ""
	}
	return u.String()
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
