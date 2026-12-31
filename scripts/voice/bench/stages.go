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

	"path/filepath"

	"sort"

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

// Time actual HTTP and in-memory paired runner requests.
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
	type row struct{ http, pair, upload float64 }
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
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/voice/transcribe", bytes.NewReader(b))
		req.Header.Set("Content-Type", "audio/wav")
		req.Header.Set("Sol-Self", "1")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		start := time.Now()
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
	}
	if len(rows) == 0 {
		return fmt.Errorf("no clean Piper clips")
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
	fmt.Printf("| HTTP voice handler, same host (wall) | %.0f |\n", med(func(r row) float64 { return r.http }))
	fmt.Printf("| paired runner over in-memory Sol (wall) | %.0f |\n", med(func(r row) float64 { return r.pair }))
	return nil
}
