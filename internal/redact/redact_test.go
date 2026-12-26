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

func TestRangesMatchString(t *testing.T) {
	r := New("hunter2-hunter2")
	for _, s := range []string{
		"plain text", "a hunter2-hunter2 b hunter2-hunter2", "key sk-abcdefghijklmnopqrstuv end", "Authorization: Bearer abcdefghijkl\nnext",
		"BEARER abcdefghijkl", "ghp_abcdefghijklmnopqrstuvwxyz", "AKIAABCDEFGHIJKLMNOP", "xoxb-1234567890-ab", "github_pat_abcdefghijklmnopqrstuv",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----", "AIza" + strings.Repeat("a", 35), "eyJabcdefgh.eyJabcdefgh.abcdefgh",
	} {
		b := []byte(s)
		for _, m := range r.Ranges(b) {
			for i := m[0]; i < m[1]; i++ {
				b[i] = '*'
			}
		}
		if (string(b) != s) != (r.String(s) != s) || r.String(string(b)) != string(b) && !strings.Contains(strings.ToLower(s), "authorization") {
			t.Errorf("%q became %q, String gives %q", s, b, r.String(s))
		}
	}
}
