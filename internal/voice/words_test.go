package voice

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The browser runs the same examples (ui/test/lib.test.js), so both calls speak alike.
func TestSharedSpeechExamples(t *testing.T) {
	b, err := os.ReadFile("../../ui/test/speech.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct{ Control, Speakable, Ends [][2]string }
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Control) == 0 || len(cases.Speakable) == 0 || len(cases.Ends) == 0 {
		t.Fatal("no examples")
	}
	for _, c := range cases.Control {
		if got := ControlOf(c[0]); string(got) != c[1] {
			t.Errorf("control %q: %q, want %q", c[0], got, c[1])
		}
	}
	for _, c := range cases.Speakable {
		if got := Speakable(c[0]); got != c[1] {
			t.Errorf("speakable %q:\n%q\nwant\n%q", c[0], got, c[1])
		}
	}
	for _, c := range cases.Ends {
		if got := c[0][:SentenceEnd(c[0], 0)]; got != c[1] {
			t.Errorf("sentence end %q: %q, want %q", c[0], got, c[1])
		}
	}
}

func TestSpeechPartsKeepEveryWord(t *testing.T) {
	text := "Here is the answer. " + strings.TrimSpace(strings.Repeat("wörd ", 400))
	parts := SpeechParts(text)
	if parts[0] != "Here is the answer." || strings.Join(parts, " ") != text {
		t.Fatalf("%q", parts)
	}
	for _, p := range parts {
		if len([]rune(p)) > 330 || len(p) > MaxText {
			t.Fatalf("part of %d characters", len([]rune(p)))
		}
	}
	for _, p := range SpeechParts(strings.Repeat("One more sentence for the voice. ", 40)) {
		if !strings.HasSuffix(p, ".") {
			t.Fatalf("cut inside a sentence: %q", p)
		}
	}
	if SpeechParts("  ") != nil {
		t.Fatal("spoke nothing")
	}
}
