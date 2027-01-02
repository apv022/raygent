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

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/devserver"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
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
// packaged TinyASR and Phonon. Chat generation, the Sol network and audio devices are simulated.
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
	seen := make(chan phonon.Selection, 64)
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		remote.ServeConn(t.Context(), nil, &presetProbe{Conn: conn, seen: seen}, caller)
	})
	core := &browserSpeech{Core: fakecore.New("fixture", fakecore.Options{})}
	core.runner.c = remote.NewClient(remote.Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "runner")
	core.runner.paths = config.Paths{ConfigDir: t.TempDir(), Node: "browser"}
	paired := solapp.New(phone.Client("raygent"), solapp.Config{Core: core})
	if err := paired.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	app := paired.Handler()
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle("/", dev)
	mux.HandleFunc("/api/voice/", func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Person", me.ID)
		r.Header.Set("Sol-Device", phone.ID)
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
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("SOL_BROWSER"), "--headless=new", "--no-sandbox", "--disable-gpu", "--use-fake-device-for-media-stream", "--autoplay-policy=no-user-gesture-required", "--user-data-dir="+t.TempDir(), server.URL+"/start")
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
		want := phonon.Selection{Model: phonon.English, Voice: "D6COLz20Hw7uh3UK"}
		if n := len(seen); n < 2 || phonon.Load(core.runner.paths.ConfigDir) != want {
			t.Fatalf("missing preview or reply (%d)", n)
		}
		for len(seen) > 0 {
			if got := <-seen; got != want {
				t.Fatalf("wrong preset sent by browser: %+v", got)
			}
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
 let sound=0,stop=0,partial=0,blocks=0,gaps=0,latest=0,ahead=0,duration=0;
 let measuring=true;
 const proto=w.AudioBufferSourceNode.prototype, start=proto.start, halt=proto.stop;
 proto.start=function(...args){
  if(measuring&&this.buffer.sampleRate===24000) {
   blocks++;
   const when=args[0]||this.context.currentTime;
   if(latest&&when-latest>1/24000)gaps++;
   duration+=this.buffer.duration;
   latest=when+this.buffer.duration;
   ahead=Math.max(ahead,latest-this.context.currentTime);
  }
  const i=this.buffer.getChannelData(0).findIndex(v=>Math.abs(v)>.01);
  if(!sound&&i>=0&&this.buffer.sampleRate===24000) sound=now()+1000*(Math.max(0,(args[0]||0)-this.context.currentTime)+i/this.buffer.sampleRate);
  return start.apply(this,args);
 };
 proto.stop=function(...args){stop=now();return halt.apply(this,args)};
 await until(()=>el('voice')&&!el('voice').disabled,'button');
 const field=name=>d.querySelector('[data-speech'+(name?'-'+name:'')+']');
 w.localStorage.setItem('raygent.voice','kokoro');
 el('status-btn').click();
 await until(()=>field('')?.value==='dME3IWyZBvmh1n1q','old preference not mapped to Toby');
 d.querySelector('[data-set="voice"]').click();
 if(field('').options.length!==42)throw Error('missing catalog');
 field('').value='D6COLz20Hw7uh3UK';
 field('').dispatchEvent(new w.Event('change',{bubbles:true}));
 field('preview').click();
 await until(()=>sound&&field('preview').textContent==='Preview','complete Brooklyn preview');
 measuring=false;
 if(blocks<3||duration<1||ahead>1.2)throw Error('unbounded or incomplete queue '+JSON.stringify({blocks,duration,ahead}));
 sound=0;
 field('preview').click();
 await until(()=>sound&&now()>sound+100,'second preview');
 field('preview').click();
 if(!stop)throw Error('preview did not stop');
 field('save').click();
 await until(()=>field('note').textContent.includes('Saved'),'voice save');
 el('settings-back').click();
 if(!el('settings').hidden)el('settings-back').click();
 sound=stop=0;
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
 report('PASS '+JSON.stringify({preview:'Brooklyn',blocks,gaps,maxAhead:ms(ahead*1000),duration:ms(duration*1000),reply:'Brooklyn',partial:partial?ms(partial-begin):null,finalAfterFile:ms(final-begin-clip.duration*1000),micToSignal:ms(sound-begin),interrupt:ms(stop-interrupt),heard}));
}catch(e){report(String(e))}}
</script>`
