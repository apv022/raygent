package builtin

import (
	"context"
	"github.com/apv022/sol/sdk/go/sol/memsol"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestOffline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("RAYGENT_NODE", "test")
	p := memsol.New().AddPerson("Alice")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	data := t.TempDir()
	go func() { done <- Run(ctx, p.Devices[0].Client("raygent"), ln, data) }()
	for _, self := range []bool{false, true} {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+ln.Addr().String()+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		want := 403
		if self {
			req.Header.Set("Sol-Self", "1")
			want = 200
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("self=%v got %d", self, res.StatusCode)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
