package appcore

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/devserver"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type browserSpeech struct {
	*fakecore.Core
	runner hotCore
}

func (s *browserSpeech) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	if q.Op == "transcribe" && q.Binding == "" {
		return voice.Result{}, voice.ErrRunnerChanged
	}
	return s.runner.Voice(ctx, q)
}

// Optional Chromium test with synthetic input, real Worklet, paired runner and
// packaged Whisper and Piper. Chat generation, the Sol network and audio devices are simulated.
func TestPairedVoiceBrowser(t *testing.T) {
	fixture := os.Getenv("RAYGENT_TEST_CALL_WAV")
	if fixture == "" {
		t.Skip("see docs/VOICE-CALLS.md for the synthetic SolDrive fixture")
	}
	data, err := os.ReadFile(fixture)
	if err != nil || !voice.ValidWAV(data) {
		t.Fatal("need a synthetic 16 kHz SolDrive WAV", err)
	}
	dev, err := devserver.New(t.Context(), devserver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	me := memsol.New().AddPerson("owner")
	phone := me.AddDevice("phone", false)
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		remote.ServeConn(t.Context(), nil, conn, caller)
	})
	core := &browserSpeech{Core: fakecore.New("fixture", fakecore.Options{})}
	core.runner.c = remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "runner")
	app := solapp.New(nil, solapp.Config{Core: core}).Handler()
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle("/", dev)
	mux.HandleFunc("/api/voice/", func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Sol-Self", "1")
		app.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /report", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
		select {
		case result <- string(b):
		default:
		}
	})
	mux.HandleFunc("GET /fixture", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(data)
	})
	mux.HandleFunc("GET /start", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, callFixture)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	runVoiceBrowser(t, server.URL+"/start", result)
}

func runVoiceBrowser(t *testing.T, url string, result <-chan string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("SOL_BROWSER"), "--headless=new", "--no-sandbox", "--disable-gpu", "--use-fake-device-for-media-stream", "--autoplay-policy=no-user-gesture-required", "--user-data-dir="+t.TempDir(), url)
	// Let Chromium stop its profile writers before TempDir cleanup.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()
	select {
	case msg := <-result:
		if !strings.HasPrefix(msg, "PASS ") {
			t.Fatal(msg)
		}
		t.Log(msg)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

const callFixture = `<iframe src="/" width="1000" height="740"></iframe><script>
const report=body=>fetch('/report',{method:'POST',body});
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
async function until(predicate,label){
 const start=performance.now();
 while (!predicate()) {
  if(performance.now()-start>18000) throw Error(label);
  await sleep(10);
 }
}
window.onload=async()=>{try{
 const w=document.querySelector('iframe').contentWindow, d=w.document;
 const el=id=>d.getElementById(id), now=()=>performance.now();
 const input=new AudioContext(), mic=input.createMediaStreamDestination();
 const track=mic.stream.getAudioTracks()[0];
 track.getSettings=()=>({echoCancellation:true});
 w.navigator.mediaDevices.getUserMedia=async()=>mic.stream;
 const clip=await input.decodeAudioData(await (await fetch('/fixture')).arrayBuffer());
 const inject=()=>{
  const src=input.createBufferSource();
  src.buffer=clip;src.connect(mic);src.start();
  return now();
 };
 let sound=0,stop=0,partial=0;
 const proto=w.AudioBufferSourceNode.prototype, start=proto.start, halt=proto.stop;
 proto.start=function(...args){
  const i=this.buffer.getChannelData(0).findIndex(v=>Math.abs(v)>.01);
  if(!sound&&i>=0) sound=now()+1000*i/this.buffer.sampleRate;
  return start.apply(this,args);
 };
 proto.stop=function(...args){stop=now();return halt.apply(this,args)};
 await until(()=>el('voice')&&!el('voice').disabled,'button');
 el('voice').click();
 const phase=()=>el('call').dataset.phase;
 await until(()=>phase()==='listening','mic '+el('call-note').textContent);
 await sleep(300);
 const begin=inject();
 await until(()=>{
  const heard=el('call-heard').textContent;
  if(!partial&&heard.startsWith('Hearing:')) partial=now();
  return heard.startsWith('You:');
 },'final');
 const final=now(),heard=el('call-heard').textContent;
 if(!heard.includes('SolDrive'))throw Error(heard);
 await until(()=>sound&&now()>sound+150,'reply');
 const interrupt=inject();
 await until(()=>stop>interrupt&&phase()==='listening','interrupt');
 el('call-end').click();
 await sleep(250);
 if(track.readyState!=='ended'||d.querySelectorAll('.msg-user').length!==1)throw Error('mic or duplicate');
 const ms=Math.round;
 report('PASS '+JSON.stringify({partial:partial?ms(partial-begin):null,finalAfterFile:ms(final-begin-clip.duration*1000),micToSignal:ms(sound-begin),interrupt:ms(stop-interrupt),heard}));
}catch(e){report(String(e))}}
</script>`
