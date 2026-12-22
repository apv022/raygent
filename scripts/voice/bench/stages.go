package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// localCore answers voice requests like a desktop host: voice.Local, which
// looks for the payload in ./voice beside this executable.
type localCore struct{ *fakecore.Core }

func (localCore) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	return voice.Local(ctx, q)
}

var whisperTimings = regexp.MustCompile(`(load|mel|encode|decode|batchd|prompt|total) time = +([0-9.]+) ms`)

// stages times one final transcription of each clip through every layer
// a request crosses: the whisper.cpp process (with its own breakdown), the
// HTTP voice handler on the same host, and a paired runner over an
// in-memory Sol connection (JSON and base64 framing, no network).
func stages(voiceDir string, clips []clip, n int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if st, err := os.Stat(filepath.Join(filepath.Dir(exe), "voice")); err != nil || !st.IsDir() {
		return fmt.Errorf("stages needs %s/voice -> %s (voice.Local looks beside the executable)", filepath.Dir(exe), voiceDir)
	}
	h := solapp.New(nil, solapp.Config{Core: localCore{fakecore.New("desktop", fakecore.Options{})}}).Handler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	mem := memsol.New()
	me := mem.AddPerson("owner")
	phone := me.AddDevice("phone", false)
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		remote.ServeConn(context.Background(), nil, conn, caller)
	})
	paired := remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "runner")
	whisper := filepath.Join(voiceDir, "whisper", "whisper-avx2")
	type row struct{ process, load, mel, encode, decode, total, http, pair, upload float64 }
	var rows []row
	for _, cl := range clips {
		if cl.Cond != "clean" || cl.Voice != "piper" || len(rows) == n {
			continue
		}
		// What the browser uploads: lead-in, speech and the 960 ms quiet tail.
		end := min(len(cl.PCM), int((cl.Off+0.96)*rate))
		b := toWAV(cl.PCM[int((cl.On-0.24)*rate):end])
		q := voice.Request{Op: "transcribe", WAV: b}
		var r row
		r.upload = float64(len(b)) / 1024
		// 1. The process alone, with whisper.cpp's own timings.
		dir, err := os.MkdirTemp("", "stages-")
		if err != nil {
			return err
		}
		in := filepath.Join(dir, "in.wav")
		if err := os.WriteFile(in, b, 0600); err != nil {
			return err
		}
		model := voice.SpeechModel(voiceDir, true, q, 4)
		args := append(voice.WhisperArgs(model, q, 4), "-f", in)
		args = append(args[:len(args):len(args)], "-otxt", "-of", filepath.Join(dir, "o"))
		var stderr bytes.Buffer
		cmd := exec.Command(whisper, removeNP(args)...)
		cmd.Stderr = &stderr
		start := time.Now()
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("whisper: %v %s", err, stderr.String())
		}
		r.process = time.Since(start).Seconds() * 1000
		for _, m := range whisperTimings.FindAllStringSubmatch(stderr.String(), -1) {
			v, _ := strconv.ParseFloat(m[2], 64)
			switch m[1] {
			case "load":
				r.load = v
			case "mel":
				r.mel = v
			case "encode":
				r.encode = v
			case "decode", "batchd", "prompt":
				r.decode += v
			case "total":
				r.total = v
			}
		}
		os.RemoveAll(dir)
		// 2. Same request through the HTTP voice handler.
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/voice/transcribe", bytes.NewReader(b))
		req.Header.Set("Content-Type", "audio/wav")
		req.Header.Set("Sol-Self", "1")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		start = time.Now()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("http %d %s", resp.StatusCode, body)
		}
		r.http = time.Since(start).Seconds() * 1000
		// 3. Same request to a paired runner over Sol (in memory).
		start = time.Now()
		if got, err := paired.Voice(context.Background(), q); err != nil || got.Error != "" || got.Text == "" {
			return fmt.Errorf("missing paired transcription: %s %v", got.Error, err)
		}
		r.pair = time.Since(start).Seconds() * 1000
		rows = append(rows, r)
		fmt.Fprintf(os.Stderr, "%s: process %.0f ms (whisper total %.0f, load %.0f, encode %.0f, decode %.0f) http %.0f paired %.0f\n",
			cl.Name, r.process, r.total, r.load, r.encode, r.decode, r.http, r.pair)
	}
	med := func(f func(row) float64) float64 {
		var x []float64
		for _, r := range rows {
			x = append(x, f(r))
		}
		sort.Float64s(x)
		return x[len(x)/2]
	}
	fmt.Printf("\n## Stage timings, final transcription (median of %d clean Piper commands)\n\n", len(rows))
	fmt.Println("| stage | ms |\n|---|---|")
	fmt.Printf("| upload size (KiB, not time) | %.0f |\n", med(func(r row) float64 { return r.upload }))
	fmt.Printf("| process start, exit and file I/O (process wall - whisper total) | %.0f |\n", med(func(r row) float64 { return r.process - r.total }))
	fmt.Printf("| model load (warm page cache) | %.0f |\n", med(func(r row) float64 { return r.load }))
	fmt.Printf("| mel spectrogram | %.0f |\n", med(func(r row) float64 { return r.mel }))
	fmt.Printf("| encoder | %.0f |\n", med(func(r row) float64 { return r.encode }))
	fmt.Printf("| decoder (beam search) | %.0f |\n", med(func(r row) float64 { return r.decode }))
	fmt.Printf("| whisper.cpp total | %.0f |\n", med(func(r row) float64 { return r.total }))
	fmt.Printf("| whisper process wall | %.0f |\n", med(func(r row) float64 { return r.process }))
	fmt.Printf("| HTTP voice handler, same host (wall) | %.0f |\n", med(func(r row) float64 { return r.http }))
	fmt.Printf("| paired runner over in-memory Sol (wall) | %.0f |\n", med(func(r row) float64 { return r.pair }))
	return peakMemory(voiceDir, clips)
}

// peakMemory runs whisper.cpp under GNU time, whose own small process is
// the parent, so the peak RSS is whisper's alone.
func peakMemory(voiceDir string, clips []clip) error {
	timer, err := exec.LookPath("time")
	if err != nil {
		fmt.Println("\n(peak memory needs /usr/bin/time)")
		return nil
	}
	var short, long []byte
	for _, cl := range clips {
		if cl.Voice == "piper" && cl.Cond == "clean" && cl.Name == "soldrive" {
			short = toWAV(cl.PCM)
		}
		if cl.Voice == "piper" && cl.Cond == "clean" && cl.Name == "long" {
			long = toWAV(cl.PCM)
		}
	}
	whisper := filepath.Join(voiceDir, "whisper", "whisper-avx2")
	fmt.Println("\n| whisper.cpp run | peak RSS MiB |\n|---|---|")
	for _, c := range []struct {
		name    string
		wav     []byte
		preview bool
	}{{"preview, Tiny, greedy, 4.3 s", short, true}, {"final, Base, beam 5 + prompt, 4.3 s", short, false}, {"final, automatic model, beam 5 + prompt, long", long, false}} {
		if c.wav == nil {
			continue
		}
		dir, err := os.MkdirTemp("", "rss-")
		if err != nil {
			return err
		}
		in := filepath.Join(dir, "in.wav")
		if err := os.WriteFile(in, c.wav, 0600); err != nil {
			return err
		}
		q := voice.Request{Op: "transcribe", WAV: c.wav, Preview: c.preview}
		args := append([]string{"-f", "%M", "-o", filepath.Join(dir, "rss"), whisper}, voice.WhisperArgs(voice.SpeechModel(voiceDir, true, q, 4), q, 4)...)
		args = append(args, "-f", in, "-otxt", "-of", filepath.Join(dir, "o"))
		if b, err := exec.Command(timer, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("time: %v %s", err, b)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "rss"))
		kb, _ := strconv.Atoi(string(bytes.TrimSpace(b)))
		fmt.Printf("| %s | %d |\n", c.name, kb/1024)
		os.RemoveAll(dir)
	}
	return nil
}

func removeNP(args []string) []string {
	out := args[:0:0]
	for _, a := range args {
		if a != "-np" {
			out = append(out, a)
		}
	}
	return out
}
