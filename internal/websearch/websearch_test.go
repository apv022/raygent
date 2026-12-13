package websearch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearXNG(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" || r.Header.Get("Authorization") != "" {
			http.Error(w, "bad", 400)
			return
		}
		fmt.Fprintf(w, `{"results":[{"title":"A  %s","url":"https://a.example/","content":"snip"},{"title":"no url"},{"title":"B","url":"https://b.example/"}]}`, r.URL.Query().Get("q"))
	}))
	defer srv.Close()
	p, err := NewSearXNG(srv.URL+"/search", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Search(context.Background(), "wombats", 5)
	if err != nil || len(res) != 2 || res[0].Title != "A wombats" || res[0].Snippet != "snip" {
		t.Fatalf("%+v %v", res, err)
	}
	if res, _ := p.Search(context.Background(), "x", 1); len(res) != 1 {
		t.Fatal("limit")
	}
	for _, bad := range []string{"ftp://x/", "https://u:p@x/", "nohost"} {
		if _, err := NewSearXNG(bad, nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
