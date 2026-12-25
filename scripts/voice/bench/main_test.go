package main

import (
	"os"
	"path/filepath"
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

func TestPreviewGrace(t *testing.T) {
	for _, tc := range []struct{ gap, want int }{{0, 40}, {5, 45}, {14, 54}, {15, 90}} {
		pcm := make([]float64, 100*320)
		for i := range pcm {
			if i/320 < 39 || i/320 >= 39+tc.gap {
				pcm[i] = .1
			}
		}
		events, _ := endpoint(candidate{Adaptive: true, First: 40, Grace: 14, Every: 50, Later: 150, MaxFrame: 2225}, pcm)
		if len(events) == 0 || events[0].frames != tc.want || !events[0].preview {
			t.Fatalf("gap %d events %+v", tc.gap, events)
		}
	}
}

// Compare only clips for which the first request moves, alternating which
// candidate runs first. Use the same cached audio as the full call matrix.
func TestPreviewPairs(t *testing.T) {
	work := os.Getenv("RAYGENT_TEST_PREVIEW_CORPUS")
	if work == "" {
		t.Skip("see docs/VOICE-CALLS.md for the synthetic corpus")
	}
	dir := os.Getenv("RAYGENT_VOICE_PAYLOAD")
	if dir == "" {
		t.Fatal("set RAYGENT_VOICE_PAYLOAD")
	}
	corpus, err := readCorpus(filepath.Join(sourceDir(), "corpus.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	clips, err := buildClips(dir, work, corpus, []string{"clean", "pink15"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var before, after candidate
	for _, c := range candidates(dir) {
		switch c.Name {
		case "prior-live":
			before = c
		case "proposed-live":
			after = c
		}
	}
	var rows []outcome
	var advances []float64
	for _, cl := range clips {
		if cl.Ref == "" {
			continue
		}
		a, ae := endpoint(before, cl.PCM)
		b, be := endpoint(after, cl.PCM)
		if ae != be || len(a) == 0 || len(b) == 0 || a[len(a)-1].frames != b[len(b)-1].frames {
			t.Fatalf("endpoint mismatch for %s/%s/%s", cl.Voice, cl.Name, cl.Cond)
		}
		if a[0].at <= b[0].at {
			continue
		}
		pair := [2]candidate{before, after}
		if len(advances)%2 == 1 {
			pair[0], pair[1] = pair[1], pair[0]
		}
		advances = append(advances, a[0].at-b[0].at)
		for _, c := range pair {
			rows = append(rows, simulate(c, cl))
		}
	}
	if len(rows) == 0 {
		t.Fatal("no changed preview deadlines")
	}
	t.Logf("%d earlier requests, median advance %s s", len(advances), quantile(advances, .5))
	report(os.Stdout, rows, dir)
}

func TestBusyPreviewAtPause(t *testing.T) {
	pcm := silence(3)
	for i := 0; i < rate*2; i++ {
		pcm[i] = .1
	}
	cl := clip{PCM: pcm, Ref: "complete", Off: 2, Cond: "clean"}
	for _, preempt := range []bool{true, false} {
		finals := 0
		c := candidate{Preempt: preempt, First: 40, Every: 50, Later: 150, MaxFrame: 2225, Decode: func(_ []float64, preview bool) decoded {
			if preview {
				return decoded{Text: "obsolete", M: voice.Measurement{Wall: 6 * time.Second}}
			}
			finals++
			return decoded{Text: "complete", M: voice.Measurement{Wall: time.Second}}
		}}
		got := simulate(c, cl)
		want := 1.96
		if preempt {
			want = 1.32
		}
		if finals != 1 || got.Final != "complete" || len(got.Partials) != 0 || got.FinalAfterEnd < want-.001 || got.FinalAfterEnd > want+.001 {
			t.Fatalf("preempt %t, finals %d: %+v", preempt, finals, got)
		}
	}
}
