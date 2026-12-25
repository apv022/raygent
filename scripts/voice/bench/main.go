// Command bench measures Raygent's speech-to-text path on synthetic audio.
//
// It synthesizes a fixed corpus with the bundled Piper voice and, when
// installed, espeak-ng; mixes noise and overlapping speech at fixed SNRs;
// builds interruption and silence clips; then replays every clip through
// a faithful copy of the browser call's endpointing (ui/voice-audio.js)
// and decodes previews and finals with real whisper.cpp runs. Capture runs
// on a simulated clock; every decode is a real process with measured wall
// time and CPU time. Nothing leaves the machine.
//
//	go run ./scripts/voice/bench -voice /path/to/raygent-app/voice -out /tmp/voicebench
//
// See docs/VOICE-BENCH.md for the method and the latest results.
package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/voice"
)

const rate = 16000

type utterance struct{ ID, Text string }

type clip struct {
	Name, Voice, Cond string
	Ref               string // words that should be heard ("" for silence)
	Tail              string // interruption: the words after the cut, which must survive
	PCM               []float64
	On, Off           float64 // speech onset and end, seconds from clip start
}

type decoded struct {
	Text string
	M    voice.Measurement
	Err  error
}

type candidate struct {
	Name     string
	Note     string
	Decode   func(pcm []float64, preview bool) decoded
	Grace    int // extra frames allowed for the first voiced preview
	First    int // first preview at this many captured frames
	Every    int // then every this many frames while under 10 s
	Later    int // and every this many after 10 s
	MaxFrame int
	Preempt  bool // a pause replaces a running preview
	Adaptive bool // endpoint against a tracked noise floor, not only a fixed level
}

type outcome struct {
	Candidate, Clip, Voice, Cond string
	Ref, Final, FirstPartial     string
	FinalModel                   string
	AudioSeconds                 float64
	Partials                     []string
	FirstPartialAt               float64 // seconds after speech onset; -1 none
	FinalAfterEnd                float64 // seconds after the end of speech
	Endpointed                   bool    // the browser VAD ended the turn by itself
	Decodes                      int
	CPU                          float64
	Errors                       []string
	Words, Edits                 int
	TermExact, TermLoose, Terms  int
	TailWords, TailHit           int
	Loop                         bool
	Halluc                       int // words heard in a silence clip
	HallucTerm                   bool
}

func main() {
	voiceDir := flag.String("voice", "", "Raygent voice payload directory (contains whisper/, piper/, models)")
	out := flag.String("out", "", "private work and result directory (default: new temp directory)")
	only := flag.String("candidates", "", "comma-separated candidate names (default all)")
	limit := flag.Int("limit", 0, "use only the first N corpus lines (0: all)")
	conds := flag.String("conds", "clean,pink15,pink5,babble10", "comma-separated noise conditions")
	merge := flag.String("report", "", "only print a report from these comma-separated results files")
	scottish := flag.Bool("scottish", false, "include the Scottish English eSpeak NG voice")
	dictation := flag.Bool("dictation", false, "decode whole recordings once, including silence, without call endpointing")
	corpusFile := flag.String("corpus", filepath.Join(sourceDir(), "corpus.tsv"), "synthetic utterance TSV (use a fresh output directory for changed scripts)")
	stageRuns := flag.Int("stages", 0, "time N final transcriptions through each layer instead of the candidate matrix")
	flag.Parse()
	if *merge != "" {
		var all []outcome
		for _, f := range strings.Split(*merge, ",") {
			var rs []outcome
			b, err := os.ReadFile(f)
			if err == nil {
				err = json.Unmarshal(b, &rs)
			}
			if err != nil {
				die(err)
			}
			all = append(all, rs...)
		}
		report(os.Stdout, all, *voiceDir)
		return
	}
	if *voiceDir == "" {
		fmt.Fprintln(os.Stderr, "need -voice")
		os.Exit(2)
	}
	if *out == "" {
		dir, err := os.MkdirTemp("", "raygent-voicebench-")
		if err != nil {
			die(err)
		}
		*out = dir
		fmt.Fprintln(os.Stderr, "Results in", dir)
	}
	if err := os.MkdirAll(*out, 0700); err != nil {
		die(err)
	}
	corpus, err := readCorpus(*corpusFile)
	if err != nil {
		die(err)
	}
	if *limit > 0 && *limit < len(corpus) {
		corpus = corpus[:*limit]
	}
	clips, err := buildClips(*voiceDir, *out, corpus, strings.Split(*conds, ","), *scottish)
	if err != nil {
		die(err)
	}
	fmt.Fprintf(os.Stderr, "%d clips\n", len(clips))
	if *stageRuns > 0 {
		if err := stages(*voiceDir, clips, *stageRuns); err != nil {
			die(err)
		}
		return
	}
	var results []outcome
	for _, c := range candidates(*voiceDir) {
		if *only != "" && !slices.Contains(strings.Split(*only, ","), c.Name) {
			continue
		}
		start := time.Now()
		for i, cl := range clips {
			if *dictation {
				results = append(results, dictate(c, cl))
			} else {
				results = append(results, simulate(c, cl))
			}
			if i%20 == 19 {
				fmt.Fprintf(os.Stderr, "%s: %d/%d\n", c.Name, i+1, len(clips))
			}
		}
		fmt.Fprintf(os.Stderr, "%s done in %s\n", c.Name, time.Since(start).Round(time.Second))
		// Save after every candidate so a long run can be stopped and merged.
		b, _ := json.MarshalIndent(results, "", " ")
		if err := os.WriteFile(filepath.Join(*out, "results.json"), b, 0o644); err != nil {
			die(err)
		}
	}
	report(os.Stdout, results, *voiceDir)
}

func die(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func sourceDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "."
	}
	return filepath.Dir(file)
}

func readCorpus(path string) ([]utterance, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	validID := regexp.MustCompile(`^[a-z0-9_-]+$`)
	var out []utterance
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := s.Text()
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		id, text, ok := strings.Cut(line, "\t")
		if !ok || !validID.MatchString(id) {
			return nil, fmt.Errorf("bad corpus line %q", line)
		}
		out = append(out, utterance{id, text})
	}
	return out, s.Err()
}

// ---- audio ----

func synth(voiceDir, work, who string, u utterance) ([]float64, error) {
	dir := filepath.Join(work, "audio", who)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	final := filepath.Join(dir, u.ID+".wav")
	if pcm, err := readWAV(final); err == nil {
		return pcm, nil
	}
	raw := filepath.Join(dir, u.ID+".raw.wav")
	var cmd *exec.Cmd
	switch who {
	case "piper":
		p := filepath.Join(voiceDir, "piper")
		cmd = exec.Command(filepath.Join(p, "piper"), "--model", filepath.Join(voiceDir, "voice.onnx"), "--output_file", raw)
		cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+p)
		cmd.Stdin = strings.NewReader(u.Text + "\n")
	case "scotland":
		cmd = exec.Command("espeak-ng", "-v", "en-gb-scotland", "-s", "165", "-w", raw, u.Text)
	case "espeak":
		cmd = exec.Command("espeak-ng", "-v", "en-us", "-s", "165", "-w", raw, u.Text)
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s %s: %v %s", who, u.ID, err, b)
	}
	if b, err := exec.Command("sox", raw, "-r", "16000", "-c", "1", "-b", "16", "-e", "signed-integer", final).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sox: %v %s", err, b)
	}
	os.Remove(raw)
	return readWAV(final)
}

func readWAV(path string) ([]float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV")
	}
	u := binary.LittleEndian
	for b = b[12:]; len(b) >= 8; {
		n := int(u.Uint32(b[4:8]))
		if n > len(b)-8 {
			n = len(b) - 8
		}
		if string(b[:4]) == "data" {
			d := b[8 : 8+n]
			pcm := make([]float64, len(d)/2)
			for i := range pcm {
				pcm[i] = float64(int16(u.Uint16(d[2*i:]))) / 32768
			}
			return pcm, nil
		}
		if 8+n+n%2 > len(b) {
			break
		}
		b = b[8+n+n%2:]
	}
	return nil, errors.New("no data chunk")
}

func toWAV(pcm []float64) []byte {
	b := make([]byte, 44+2*len(pcm))
	u := binary.LittleEndian
	copy(b, "RIFF")
	u.PutUint32(b[4:], uint32(36+2*len(pcm)))
	copy(b[8:], "WAVEfmt ")
	u.PutUint32(b[16:], 16)
	u.PutUint16(b[20:], 1)
	u.PutUint16(b[22:], 1)
	u.PutUint32(b[24:], rate)
	u.PutUint32(b[28:], 2*rate)
	u.PutUint16(b[32:], 2)
	u.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	u.PutUint32(b[40:], uint32(2*len(pcm)))
	for i, x := range pcm {
		x = math.Max(-1, math.Min(1, x))
		v := int16(x * 32767)
		u.PutUint16(b[44+2*i:], uint16(v))
	}
	return b
}

func rms(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s / float64(len(x)))
}

// trim drops leading and trailing synthesizer silence so onsets are known.
func trim(x []float64) []float64 {
	const w = 160
	first, last := 0, len(x)
	for first+w < len(x) && rms(x[first:first+w]) < 0.004 {
		first += w
	}
	for last-w > first && rms(x[last-w:last]) < 0.004 {
		last -= w
	}
	return x[first:last]
}

func scale(x []float64, target float64) []float64 {
	g := target / math.Max(rms(x), 1e-9)
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = v * g
	}
	return out
}

func silence(sec float64) []float64 { return make([]float64, int(sec*rate)) }

func pink(n int, seed int64) []float64 {
	r := rand.New(rand.NewSource(seed))
	out := make([]float64, n)
	var b0, b1, b2, b3, b4, b5, b6 float64
	for i := range out {
		w := r.Float64()*2 - 1
		b0 = 0.99886*b0 + w*0.0555179
		b1 = 0.99332*b1 + w*0.0750759
		b2 = 0.96900*b2 + w*0.1538520
		b3 = 0.86650*b3 + w*0.3104856
		b4 = 0.55000*b4 + w*0.5329522
		b5 = -0.7616*b5 - w*0.0168980
		out[i] = b0 + b1 + b2 + b3 + b4 + b5 + b6 + w*0.5362
		b6 = w * 0.115926
	}
	return out
}

func mix(speech, noise []float64, speechRMS, snr float64) []float64 {
	g := speechRMS / (math.Max(rms(noise), 1e-9) * math.Pow(10, snr/20))
	out := make([]float64, len(speech))
	for i := range out {
		out[i] = speech[i] + g*noise[i%len(noise)]
	}
	return out
}

const level = 0.07 // speech RMS after the browser's gain control, about -23 dBFS

// shape pads speech the way the browser capture does: a short lead-in and
// enough tail for the endpointing to finish.
func shape(speech []float64) ([]float64, float64, float64) {
	pre, post := silence(0.3), silence(1.6)
	pcm := append(append(append([]float64{}, pre...), speech...), post...)
	return pcm, 0.3, 0.3 + float64(len(speech))/rate
}

func buildClips(voiceDir, work string, corpus []utterance, conds []string, scottish bool) ([]clip, error) {
	voices := []string{"piper"}
	if _, err := exec.LookPath("espeak-ng"); err == nil {
		voices = append(voices, "espeak")
	}
	if scottish {
		voices = append(voices, "scotland")
	}
	speech := map[string]map[string][]float64{}
	for _, who := range voices {
		speech[who] = map[string][]float64{}
		for _, u := range corpus {
			pcm, err := synth(voiceDir, work, who, u)
			if err != nil {
				return nil, err
			}
			speech[who][u.ID] = scale(trim(pcm), level)
		}
	}
	var clips []clip
	for vi, who := range voices {
		other := voices[(vi+1)%len(voices)]
		var babble []float64
		for _, u := range corpus {
			babble = append(babble, speech[other][u.ID]...)
		}
		for ui, u := range corpus {
			for _, cond := range conds {
				pcm, on, off := shape(speech[who][u.ID])
				switch cond {
				case "clean":
				case "pink15", "pink5":
					snr := map[string]float64{"pink15": 15, "pink5": 5}[cond]
					pcm = mix(pcm, pink(len(pcm), int64(ui+1)), level, snr)
				case "babble10":
					start := (ui * 7919) % max(1, len(babble)-len(pcm))
					pcm = mix(pcm, babble[start:], level, 10)
				default:
					return nil, fmt.Errorf("unknown condition %q", cond)
				}
				clips = append(clips, clip{Name: u.ID, Voice: who, Cond: cond, Ref: u.Text, PCM: pcm, On: on, Off: off})
			}
		}
		// Interruptions: speech cut mid-word, a short pause, a second
		// request. Only the second request must survive intact.
		for i := 0; i+1 < len(corpus) && i < 10; i += 2 {
			a, b := speech[who][corpus[i].ID], speech[who][corpus[i+1].ID]
			cut := a[:len(a)*55/100]
			body := append(append(append([]float64{}, cut...), silence(0.45)...), b...)
			pcm, on, off := shape(body)
			clips = append(clips, clip{Name: corpus[i].ID + "+" + corpus[i+1].ID, Voice: who, Cond: "interrupt",
				Tail: corpus[i+1].Text, PCM: pcm, On: on, Off: off})
		}
		if vi == 0 {
			// Nothing to hear. Any words are hallucinations; vocabulary
			// words would show the prompt leaking into the transcript.
			for k, noise := range map[string][]float64{
				"silence": silence(3), "pink-floor": scale(pink(3*rate, 99), 0.01), "pink-loud": scale(pink(3*rate, 98), 0.03),
			} {
				clips = append(clips, clip{Name: k, Voice: "-", Cond: "nospeech", PCM: noise, On: 0.3, Off: 0.3})
			}
		}
	}
	sort.SliceStable(clips, func(i, j int) bool { return clips[i].Cond == "nospeech" && clips[j].Cond != "nospeech" })
	return clips, nil
}

// ---- the browser's endpointing, frame for frame (ui/voice-audio.js) ----

type event struct {
	at      float64
	preview bool // display-only (greedy) decode
	resume  bool // renewed speech cancels the previous request
	tail    bool // speculative final in the 320 ms quiet tail
	final   bool
	frames  int
	reuse   bool
}

func endpoint(c candidate, pcm []float64) (events []event, ended bool) {
	const frame = rate / 50
	var pre [][]float64
	var frames [][]float64
	quiet, loud := 0, 0
	candidateTail, previewed := false, false
	var floor noiseFloor
	wasVoiced := false
	for i := 0; i+frame <= len(pcm); i += frame {
		f := pcm[i : i+frame]
		r := rms(f)
		voiced, soft := r > 0.012, r > 0.004
		if c.Adaptive {
			fl := floor.add(r)
			voiced, soft = r > math.Max(0.012, 2.5*math.Min(fl, 0.02)), r > math.Max(0.004, 2*math.Min(fl, 0.02))
		}
		at := float64(i+frame) / rate
		if frames == nil {
			pre = append(pre, f)
			if len(pre) > 12 {
				pre = pre[1:]
			}
			if voiced {
				loud++
			} else {
				loud = 0
			}
			if loud >= 3 {
				frames = append([][]float64{}, pre...)
			}
			continue
		}
		frames = append(frames, f)
		if voiced && (!c.Adaptive || wasVoiced) {
			if quiet >= 16 && c.Grace > 0 {
				events = append(events, event{at: at, resume: true, frames: len(frames)})
			}
			quiet = 0
		} else if !voiced {
			quiet++
		}
		wasVoiced = voiced
		n := len(frames)
		if soft {
			candidateTail = false
		}
		need := 32
		if n-quiet >= 75 {
			need = 48
		}
		if quiet < need && n < c.MaxFrame {
			tail := quiet == 16 && n-quiet >= 13 && (!voiced || c.Grace == 0)
			every := c.Every
			if n >= 500 {
				every = c.Later
			}
			first := n >= c.First && n <= c.First+c.Grace && (!previewed || c.Grace == 0)
			if tail || (voiced && (first || (n > c.First && (n-c.First)%every == 0))) {
				previewed = true
				events = append(events, event{at: at, preview: !tail, tail: tail, frames: n})
				candidateTail = tail // simulate clears it if the preview was skipped
			}
			continue
		}
		if n-quiet < 13 { // too short: the browser restarts capture
			previewed = false
			frames, pre, quiet, loud, candidateTail, wasVoiced = nil, nil, 0, 0, false, false
			continue
		}
		events = append(events, event{at: at, final: true, frames: n, reuse: candidateTail})
		return events, true
	}
	if frames != nil {
		events = append(events, event{at: float64(len(pcm)) / rate, final: true, frames: len(frames)})
	}
	return events, false
}

// noiseFloor mirrors noiseFloor in ui/voice-audio.js: the quietest 20 ms
// frame of the last six half-second bins plus the current one.
type noiseFloor struct {
	cur  float64
	n    int
	mins []float64
}

func (f *noiseFloor) add(r float64) float64 {
	if f.n == 0 {
		f.cur = math.Inf(1)
	}
	f.cur = math.Min(f.cur, r)
	if f.n++; f.n == 25 {
		f.mins = append(f.mins, f.cur)
		if len(f.mins) > 6 {
			f.mins = f.mins[1:]
		}
		f.n = 0
	}
	low := f.cur
	if f.n == 0 {
		low = math.Inf(1)
	}
	for _, m := range f.mins {
		low = math.Min(low, m)
	}
	return low
}

// Dictation submits a single recording, even when it contains only silence.
func dictate(c candidate, cl clip) outcome {
	d := c.Decode(cl.PCM, false)
	o := outcome{
		Candidate: c.Name + "-dictation", Clip: cl.Name, Voice: cl.Voice, Cond: cl.Cond, Ref: cl.Ref,
		FinalModel: d.M.Model, AudioSeconds: float64(len(cl.PCM)) / rate, Final: d.Text,
		FirstPartialAt: -1, FinalAfterEnd: d.M.Wall.Seconds(), Endpointed: true, Decodes: 1, CPU: d.M.CPU.Seconds(),
	}
	if d.Err != nil {
		o.Errors = []string{d.Err.Error()}
	}
	score(&o, cl)
	return o
}

func simulate(c candidate, cl clip) outcome {
	o := outcome{Candidate: c.Name, Clip: cl.Name, Voice: cl.Voice, Cond: cl.Cond, Ref: cl.Ref, FirstPartialAt: -1, FinalAfterEnd: -1}
	events, ended := endpoint(c, cl.PCM)
	o.Endpointed = ended
	// The capture starts with the 12-frame lead-in before onset detection.
	captureStart := -1.0
	snap := func(e event) []float64 {
		end := int(e.at * rate)
		start := end - e.frames*(rate/50)
		if captureStart < 0 {
			captureStart = float64(start) / rate
		}
		return cl.PCM[max(0, start):end]
	}
	busyUntil := 0.0
	var tailText string
	var tailInFlight bool
	tailOK := false
	run := func(pcm []float64, preview bool) decoded {
		d := c.Decode(pcm, preview)
		if !preview {
			o.FinalModel = d.M.Model
			o.AudioSeconds = float64(len(pcm)) / rate
		}
		o.Decodes++
		o.CPU += d.M.CPU.Seconds()
		if d.Err != nil {
			o.Errors = append(o.Errors, d.Err.Error())
		}
		return d
	}
	// Publish only snapshots completed before the next cancellation or endpoint.
	var pending string
	for _, e := range events {
		if pending != "" && busyUntil <= e.at {
			o.Partials = append(o.Partials, pending)
			if o.FirstPartialAt < 0 {
				o.FirstPartialAt = busyUntil - cl.On
				o.FirstPartial = pending
			}
			pending = ""
		}
		if e.resume {
			pending, tailOK, busyUntil = "", false, e.at
			continue
		}
		pcm := snap(e)
		if !e.final {
			if e.at < busyUntil && !(e.tail && c.Preempt) {
				if e.tail {
					tailOK = false
				}
				continue
			}
			d := run(pcm, e.preview)
			busyUntil = e.at + d.M.Wall.Seconds()
			text := strings.TrimSpace(d.Text)
			pending = text
			tailInFlight = e.tail
			if e.tail {
				tailText, tailOK = text, d.Err == nil
			} else {
				tailOK = false
			}
			continue
		}
		at := e.at // an obsolete partial is cancelled at the endpoint
		if e.reuse && tailInFlight {
			at = math.Max(at, busyUntil)
		}
		if e.reuse && tailOK && tailText != "" {
			o.Final = tailText
		} else {
			d := run(pcm, false)
			at += d.M.Wall.Seconds()
			o.Final = strings.TrimSpace(d.Text)
		}
		o.FinalAfterEnd = at - cl.Off
	}
	score(&o, cl)
	return o
}

// ---- scoring ----

var ones = map[string]int{"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9,
	"ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19}
var tens = map[string]int{"twenty": 20, "thirty": 30, "forty": 40, "fifty": 50}
var punct = regexp.MustCompile(`[^a-z0-9' ]+`)

// norm lowercases, writes the fixed names canonically, splits times and
// turns number words into digits so "four forty four PM" equals "4:44 p.m.".
func norm(s string) []string {
	s = strings.ToLower(voice.Canonical(s))
	s = strings.NewReplacer("p.m.", " pm ", "a.m.", " am ", "-", " ", ":", " ", "/", " ").Replace(s)
	s = punct.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "'", "")
	var out []string
	words := strings.Fields(s)
	for i := 0; i < len(words); i++ {
		w := words[i]
		if t, ok := tens[w]; ok {
			if i+1 < len(words) {
				if o, ok := ones[words[i+1]]; ok && o < 10 && o > 0 {
					out = append(out, strconv.Itoa(t+o))
					i++
					continue
				}
			}
			out = append(out, strconv.Itoa(t))
			continue
		}
		if o, ok := ones[w]; ok {
			out = append(out, strconv.Itoa(o))
			continue
		}
		if m, ok := strings.CutSuffix(w, "pm"); ok && m != "" && isNum(m) {
			out = append(out, m, "pm")
			continue
		}
		out = append(out, w)
	}
	return out
}

func isNum(s string) bool { _, err := strconv.Atoi(s); return err == nil }

func edits(ref, hyp []string) int {
	d := make([]int, len(hyp)+1)
	for j := range d {
		d[j] = j
	}
	for i := 1; i <= len(ref); i++ {
		prev := d[0]
		d[0] = i
		for j := 1; j <= len(hyp); j++ {
			cur := d[j]
			cost := 1
			if ref[i-1] == hyp[j-1] {
				cost = 0
			}
			d[j] = min(d[j]+1, d[j-1]+1, prev+cost)
			prev = cur
		}
	}
	return d[len(hyp)]
}

// loopy reports a phrase repeated back to back: one word five times, or
// two to eight words three times.
func loopy(s string) bool {
	w := norm(s)
	for i := range w {
		for k := 1; k <= 8; k++ {
			reps := 1
			for i+(reps+1)*k <= len(w) && slices.Equal(w[i:i+k], w[i+reps*k:i+(reps+1)*k]) {
				reps++
			}
			if reps >= 5 || k > 1 && reps >= 3 {
				return true
			}
		}
	}
	return false
}

func score(o *outcome, cl clip) {
	hyp := norm(o.Final)
	o.Loop = loopy(o.Final)
	switch cl.Cond {
	case "nospeech":
		o.Halluc = len(hyp)
		low := strings.ToLower(o.Final)
		for _, t := range voice.Vocabulary {
			if strings.Contains(strings.ReplaceAll(low, " ", ""), strings.ToLower(strings.ReplaceAll(t, " ", ""))) {
				o.HallucTerm = true
			}
		}
		return
	case "interrupt":
		tail := norm(cl.Tail)
		o.TailWords = len(tail)
		// Count tail words heard in order at the end of the hypothesis.
		j := len(hyp) - 1
		for i := len(tail) - 1; i >= 0 && j >= 0; i-- {
			for k := j; k >= 0 && k >= j-3; k-- {
				if hyp[k] == tail[i] {
					o.TailHit++
					j = k - 1
					break
				}
			}
		}
		return
	}
	ref := norm(cl.Ref)
	o.Words, o.Edits = len(ref), edits(ref, hyp)
	for _, t := range voice.Vocabulary {
		for range strings.Count(cl.Ref, t) {
			o.Terms++
			if strings.Contains(o.Final, t) {
				o.TermExact++
			}
			squash := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }
			if strings.Contains(squash(o.Final), squash(t)) {
				o.TermLoose++
			}
		}
	}
}

// ---- candidates ----

func candidates(voiceDir string) []candidate {
	whisper := filepath.Join(voiceDir, "whisper", "whisper-avx2")
	if _, err := os.Stat(whisper); err != nil {
		whisper = filepath.Join(voiceDir, "whisper", "whisper-cli")
	}
	threads := min(4, runtime.NumCPU())
	legacyClean := func(s string) (string, error) {
		s = strings.TrimSpace(s)
		prev, run := "", 0
		for _, w := range strings.Fields(s) {
			if w != prev {
				prev, run = w, 0
			}
			run++
			if run >= 12 {
				return "", errors.New("loop")
			}
		}
		return s, nil
	}
	// raw runs whisper.cpp directly with argument edits, for variants that
	// are not (or no longer) the production configuration.
	raw := func(edit func(args []string, preview bool, wavBytes int) []string, clean func(string) (string, error), tinyOnly bool) func([]float64, bool) decoded {
		return func(pcm []float64, preview bool) decoded {
			b := toWAV(pcm)
			q := voice.Request{Op: "transcribe", WAV: b, Preview: preview}
			// Historical configurations used Base only through eight seconds.
			model := voice.SpeechModel(voiceDir, !tinyOnly && len(b) <= 44+8*32000, q, threads)
			args := edit(voice.WhisperArgs(model, q, threads), preview, len(b))
			return execWhisper(whisper, args, b, model, preview, clean)
		}
	}
	withoutPrompt := func(args []string) []string {
		if i := slices.Index(args, "--prompt"); i >= 0 {
			return append(args[:i:i], args[i+2:]...)
		}
		return args
	}
	legacy := func(args []string, preview bool, _ int) []string {
		return append(withoutPrompt(args), "-nt")
	}
	engine := func(threads int, tiny bool) func([]float64, bool) decoded {
		return func(pcm []float64, preview bool) decoded {
			var m voice.Measurement
			e := voice.Engine{Dir: voiceDir, Threads: threads, TinyOnly: tiny, Measure: func(x voice.Measurement) { m = x }}
			out, err := e.Voice(context.Background(), voice.Request{Op: "transcribe", WAV: toWAV(pcm), Preview: preview})
			return decoded{Text: out.Text, M: m, Err: err}
		}
	}
	prod := engine(threads, false)
	old := candidate{First: 75, Every: 100, Later: 250, MaxFrame: 2225}
	with := func(c candidate, name, note string, d func([]float64, bool) decoded) candidate {
		c.Name, c.Note, c.Decode = name, note, d
		return c
	}
	fast := candidate{First: 40, Every: 50, Later: 150, MaxFrame: 2225, Adaptive: true}
	prior := fast
	fast.Grace = 14
	beforePause := fast
	fast.Preempt = true
	return []candidate{
		with(prior, "prior-live", "integrated voice before the first-preview grace window", prod),
		with(old, "v0.3.16", "shipped: -nt, no prompt, previews at 1.5 s then every 2 s", raw(legacy, legacyClean, false)),
		with(old, "timestamps", "v0.3.16 without -nt", raw(func(a []string, p bool, n int) []string { return withoutPrompt(a) }, legacyClean, false)),
		with(old, "prompt-all", "timestamps + vocabulary prompt on previews too", raw(func(a []string, p bool, n int) []string {
			if p {
				a = append(a, "--prompt", voice.Prompt(nil))
			}
			return a
		}, voice.Clean, false)),
		with(old, "proposed", "timestamps, prompt on finals, Clean(); shipped endpointing and preview cadence", prod),
		with(beforePause, "before-pause", "busy preview blocks speculation until endpoint", prod),
		with(fast, "tiny-live", "Tiny finals with the accelerated binary when available", engine(threads, true)),
		with(fast, "proposed-live", "proposed + noise-floor endpointing + previews at 0.8 s then every 1 s (ui change)", prod),
		with(fast, "beam2", "Two beams on finals", raw(func(a []string, p bool, n int) []string {
			if !p {
				return append(a, "-bs", "2", "-bo", "2")
			}
			return a
		}, voice.Clean, false)),
		with(fast, "base8", "Earlier eight-second Base cutoff", raw(func(a []string, p bool, n int) []string {
			return a
		}, voice.Clean, false)),
		with(fast, "live-tiny-only", "proposed-live on a host without AVX2 (Tiny finals; this machine's AVX2 build)", raw(func(a []string, p bool, n int) []string { return a }, voice.Clean, true)),
		with(fast, "live-1-thread", "proposed-live with one decoder thread, a stand-in for a slower host", engine(1, false)),
	}
}

func execWhisper(bin string, args []string, wav []byte, model string, preview bool, clean func(string) (string, error)) decoded {
	dir, err := os.MkdirTemp("", "voicebench-")
	if err != nil {
		return decoded{Err: err}
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in.wav"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, wav, 0o600); err != nil {
		return decoded{Err: err}
	}
	// The shipped engine stopped any run after 55 s; keep that bound.
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(args, "-f", in, "-otxt", "-of", out)...)
	start := time.Now()
	err = cmd.Run()
	d := decoded{M: voice.Measurement{Preview: preview, Model: filepath.Base(model), Wall: time.Since(start)}}
	if cmd.ProcessState != nil {
		d.M.CPU = cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
	}
	if ctx.Err() != nil {
		d.Err = errors.New("timed out after 55 s")
		return d
	}
	if err != nil {
		d.Err = err
		return d
	}
	b, err := os.ReadFile(out + ".txt")
	if err != nil {
		d.Err = err
		return d
	}
	d.Text, d.Err = clean(strings.ReplaceAll(string(b), "\n", " "))
	return d
}

// ---- report ----

func pct(a, b int) string {
	if b == 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(a)/float64(b))
}

func quantile(x []float64, q float64) string {
	if len(x) == 0 {
		return "–"
	}
	sort.Float64s(x)
	return fmt.Sprintf("%.2f", x[min(len(x)-1, int(q*float64(len(x))))])
}

// Keep the evaluation vocabulary independent of the decoder prompt. Count
// each occurrence once, matching multi-word names before standalone Sol.
var benchmarkName = regexp.MustCompile(`(?i)\b(Sol Notes|Sol Calendar|Sol Tasks|SolDrive|Sol|Raygent|Raypass|Raychat|Ares|Thoth|Android|GitHub|SSH|Priya|Jordan|Vancouver|Surrey|Burnaby|Monero)\b`)

func nameRecall(ref, final string) (hit, total int) {
	have := map[string]int{}
	for _, name := range benchmarkName.FindAllString(strings.ToLower(final), -1) {
		have[name]++
	}
	for _, name := range benchmarkName.FindAllString(strings.ToLower(ref), -1) {
		total++
		if have[name] > 0 {
			hit++
			have[name]--
		}
	}
	return
}

func report(w *os.File, rs []outcome, voiceDir string) {
	fmt.Fprintf(w, "# Raygent voice bench\n\n%s, %d CPUs, %s/%s, whisper.cpp payload %s\n\n", time.Now().Format("2006-01-02"), runtime.NumCPU(), runtime.GOOS, runtime.GOARCH, voiceDir)
	var names []string
	for _, r := range rs {
		if !slices.Contains(names, r.Candidate) {
			names = append(names, r.Candidate)
		}
	}
	groups := []string{"clean", "pink15", "pink5", "babble10"}
	fmt.Fprintln(w, "| candidate | cond | clips | WER | SolDrive-family names exact / heard | name recall | first partial p50 / p90 s | final after speech end or dictation stop p50 / p90 s | no endpoint | CPU s/utt | loops | errors |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, n := range names {
		for _, g := range append(groups, "all") {
			var words, eds, te, tl, tt, clips, noEnd, loops, errs, nameHits, nameTotal int
			var fp, fin []float64
			cpu := 0.0
			for _, r := range rs {
				if r.Candidate != n || r.Cond == "interrupt" || r.Cond == "nospeech" || (g != "all" && r.Cond != g) {
					continue
				}
				clips++
				words += r.Words
				eds += r.Edits
				te += r.TermExact
				tl += r.TermLoose
				tt += r.Terms
				if r.FirstPartialAt >= 0 {
					fp = append(fp, r.FirstPartialAt)
				}
				if r.FinalAfterEnd >= 0 && r.Endpointed {
					fin = append(fin, r.FinalAfterEnd)
				}
				if !r.Endpointed {
					noEnd++
				}
				if r.Loop {
					loops++
				}
				errs += len(r.Errors)
				cpu += r.CPU
				h, t := nameRecall(r.Ref, r.Final)
				nameHits += h
				nameTotal += t
			}
			if clips == 0 {
				continue
			}
			fmt.Fprintf(w, "| %s | %s | %d | %.1f%% | %s / %s | %d/%d | %s / %s | %s / %s | %d | %.2f | %d | %d |\n", n, g, clips,
				100*float64(eds)/float64(max(1, words)), pct(te, tt), pct(tl, tt), nameHits, nameTotal, quantile(fp, 0.5), quantile(fp, 0.9),
				quantile(fin, 0.5), quantile(fin, 0.9), noEnd, cpu/float64(clips), loops, errs)
		}
	}
	fmt.Fprintln(w, "\n| candidate | interruption: second request words kept | loops | interruption errors | no-speech clips with words (word count) | prompt names leaked | control errors |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
	for _, n := range names {
		var hit, tot, loops, interruptionErrors, hall, leak, ns, hallucWords, controlErrors int
		for _, r := range rs {
			if r.Candidate != n {
				continue
			}
			if r.Cond == "interrupt" {
				interruptionErrors += len(r.Errors)
				hit += r.TailHit
				tot += r.TailWords
				if r.Loop {
					loops++
				}
			}
			if r.Cond == "nospeech" {
				ns++
				controlErrors += len(r.Errors)
				if r.Halluc > 0 {
					hall++
					hallucWords += r.Halluc
				}
				if r.HallucTerm {
					leak++
				}
			}
		}
		fmt.Fprintf(w, "| %s | %s | %d | %d | %d of %d (%d) | %d | %d |\n", n, pct(hit, tot), loops, interruptionErrors, hall, ns, hallucWords, leak, controlErrors)
	}
	fmt.Fprintln(w, "\nThe SolDrive request (\"How many folders are in my SolDrive?\"):")
	fmt.Fprintln(w, "\n| candidate | voice | cond | first partial | final |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	for _, r := range rs {
		if r.Clip == "soldrive" && (r.Cond == "clean" || r.Cond == "pink15") {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s |\n", r.Candidate, r.Voice, r.Cond, r.FirstPartial, r.Final)
		}
	}
}
