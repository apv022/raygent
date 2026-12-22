package main

import (
	"testing"
	"time"

	"github.com/apv022/raygent/internal/voice"
)

func TestDictationIncludesSilenceAndPauses(t *testing.T) {
	calls := 0
	c := candidate{Name: "fixture", Decode: func(pcm []float64, preview bool) decoded {
		calls++
		if preview || len(pcm) != 3*rate {
			t.Fatal("expected entire recording once as a final")
		}
		return decoded{Text: "Open SolDrive", M: voice.Measurement{Wall: time.Millisecond * 500, Model: "fixture"}}
	}}
	cl := clip{Cond: "nospeech", PCM: silence(3)}
	o := dictate(c, cl)
	if calls != 1 || o.Halluc != 2 || !o.HallucTerm || o.FirstPartialAt != -1 || o.FinalAfterEnd != .5 || o.FinalModel != "fixture" {
		t.Fatalf("silence: %+v", o)
	}
	cl.Cond, cl.Ref = "clean", "Open SolDrive"
	cl.PCM[rate/4], cl.PCM[2*rate] = .1, .1
	o = dictate(c, cl)
	if calls != 2 || o.Edits != 0 || o.TermExact != 1 || o.Words != 2 || o.AudioSeconds != 3 {
		t.Fatalf("paused: %+v", o)
	}
}

func TestNameRecall(t *testing.T) {
	hit, total := nameRecall("Sol Notes, Sol, Ares, Ares and Thoth", "Sol Notes, ares, parasol, Thoths")
	if hit != 2 || total != 5 {
		t.Fatalf("got %d of %d", hit, total)
	}
}
