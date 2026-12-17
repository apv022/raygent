package anchordownload

import (
	"testing"
	"time"
)

func TestScopedGrant(t *testing.T) {
	g := NewGrants("anchor")
	now := time.Unix(0, 0)
	g.now = func() time.Time { return now }
	r := Request{ID: "job", Runner: "anchor", URL: "https://example.com/file", Name: "file"}
	if g.Approve("phone", "phone", r) == nil {
		t.Fatal("phone minted its own grant")
	}
	if err := g.Approve("anchor", "phone", r); err != nil {
		t.Fatal(err)
	}
	changed := r
	changed.URL += "2"
	if g.Consume("other", r) || g.Consume("phone", changed) {
		t.Fatal("wrong scope accepted")
	}
	if !g.Consume("phone", r) || g.Consume("phone", r) {
		t.Fatal("not single-use")
	}
	if err := g.Approve("anchor", "phone", r); err != nil {
		t.Fatal(err)
	}
	if g.Revoke("phone", "phone", r) || !g.Revoke("anchor", "phone", r) || g.Consume("phone", r) {
		t.Fatal("bad revocation")
	}
	if err := g.Approve("anchor", "phone", r); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	if g.Consume("phone", r) {
		t.Fatal("expired approval accepted")
	}
}
