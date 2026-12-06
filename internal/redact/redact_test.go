package redact

import (
	"strings"
	"testing"
)

func TestExactValues(t *testing.T) {
	r := New("hunter2hunter2", "short")
	got := r.String("key=hunter2hunter2 and short stays")
	if strings.Contains(got, "hunter2hunter2") {
		t.Fatalf("exact value not redacted: %q", got)
	}
	if !strings.Contains(got, "short stays") {
		t.Fatalf("value under the minimum length was redacted: %q", got)
	}
}

func TestLongestValueFirst(t *testing.T) {
	r := New("abcdefgh", "abcdefgh-ijklmnop")
	if got := r.String("x abcdefgh-ijklmnop y"); got != "x "+Marker+" y" {
		t.Fatalf("got %q", got)
	}
}

func TestPatterns(t *testing.T) {
	var r *Redactor // nil redacts patterns only
	cases := []string{
		"sk-abcdefghijklmnopqrstuv",
		"ghp_abcdefghijklmnopqrstuvwxyz0123",
		"AKIAABCDEFGHIJKLMNOP",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----",
	}
	for _, c := range cases {
		if got := r.String("before " + c + " after"); strings.Contains(got, c) {
			t.Errorf("pattern not redacted: %q", got)
		}
	}
	if got := r.String("Authorization: Bearer abc.def.ghi-123"); strings.Contains(got, "abc.def") {
		t.Errorf("auth header not redacted: %q", got)
	}
	if got := r.String("an ordinary sentence"); got != "an ordinary sentence" {
		t.Errorf("ordinary text changed: %q", got)
	}
}
