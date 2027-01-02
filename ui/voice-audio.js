// Capture stays at 16 kHz on Android. Playback always uses Phonon's native 24 kHz.
import { PCMPlayer, readPCM } from '/pcm.js';
export class CallAudio {
  constructor() {
    const Context = globalThis.AudioContext || globalThis.webkitAudioContext;
    if (!Context || !navigator.mediaDevices?.getUserMedia)
      throw new Error('Microphone access requires localhost or HTTPS and a browser with audio capture.');
    this.ctx = new Context();
    this.player = new PCMPlayer(this.ctx);
    this.pending = [];
    this.drains = [];
    this.ready = this.ctx.resume();
    this.ready.catch(() => {}); // startCall may still be checking the voice host
    this.closed = false;
  }
  async open() {
    await this.ready;
    if (this.closed) return;
    await this.ctx.audioWorklet.addModule('/voice-worklet.js');
    if (this.closed) return;
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      video: false,
    });
    if (this.closed) { stream.getTracks().forEach(t => t.stop()); return; }
    this.stream = stream;
    this.source = this.ctx.createMediaStreamSource(stream);
    this.tap = new AudioWorkletNode(this.ctx, 'raygent-mic', { outputChannelCount: [1] });
    this.captureGeneration = 0;
    this.tap.port.onmessage = ({data}) => {
      if (data.generation === this.captureGeneration) this.frame(data.frame);
    };
    this.source.connect(this.tap).connect(this.ctx.destination); // the processor outputs silence
    for (const track of stream.getTracks()) track.addEventListener('ended', () => this.onlost?.());
    this.pause();
  }
  // Hand off only after the visible call has microphone permission and
  // Android confirms the foreground notification. No second open input.
  useNative() {
    this.native = true;
    this.track(false);
    this.stream.getTracks().forEach(t => t.stop());
    this.stream = null;
    this.source.disconnect();
    this.tap.port.close();
    this.tap.disconnect();
    this.tap = this.source = null;
  }
  nativeTick(generation, pcm, echo, play, queued, bufferFrames = 5760) {
    if (!this.native || this.closed) return null;
    this.echo = echo;
    if (generation === this.captureGeneration && this.enabled && pcm) {
      const bytes = Uint8Array.from(atob(pcm), c => c.charCodeAt(0));
      if (bytes.length !== 1280) return null;
      const samples = new Int16Array(bytes.buffer);
      for (let i = 0; i < samples.length && generation === this.captureGeneration; i += 320)
        this.frame(Float32Array.from(samples.subarray(i, i+320), x => x / 32768));
    }
    const next = {capture: this.enabled ? this.captureGeneration : -1, play: this.playGeneration || 0};
    if (this.pending.length && (play !== next.play || queued < bufferFrames)) {
      next.audio = btoa(String.fromCharCode(...this.pending.shift()));
      this.writable?.();
      this.writable = null;
    } else if (!this.pending.length && this.drains.length) {
      if (queued === 0) this.drains.splice(0).forEach(done => done());
      else next.drain = true;
    }
    return next;
  }
  // Manual dictation shares the microphone, generation fence and speech
  // detector, but leaves pauses intact until the owner stops recording.
  record(onFrame) {
    this.pause();
    this.onFrame = onFrame;
    this.track(true);
  }
  // onNothing, when given, hears of a noise too short to be speech; otherwise it is skipped.
  capture(onSpeech, onPreview, onResume, onNothing) {
    this.pause();
    this.onNothing = onNothing;
    this.cb = onSpeech;
    this.onResume = onResume;
    this.preview = onPreview;
    this.track(true);
  }
  monitor(onInterrupt, playing) {
    // Without echo cancellation the microphone would hear the reply. Silence has no echo.
    if (playing && !(this.native ? this.echo : this.stream?.getAudioTracks()[0]?.getSettings?.().echoCancellation)) return;
    this.pause();
    this.interrupt = onInterrupt;
    this.trigger = playing ? 0.035 : 0.015;
    this.window = [];
    this.track(true);
  }
  track(enabled) {
    // Queued worklet messages from before a mute cannot enter the next turn.
    this.enabled = enabled;
    this.captureGeneration++;
    this.tap?.port.postMessage({enabled, generation: this.captureGeneration});
    for (const t of this.stream?.getAudioTracks() || []) t.enabled = enabled;
  }
  pause() {
    this.track(false);
    this.onFrame = this.cb = this.preview = this.interrupt = this.onResume = this.onNothing = null;
    this.finishing = false;
    this.candidate = false;
    this.previewed = false;
    this.pre = [];
    this.frames = null;
    this.quiet = this.loud = this.idle = 0;
    this.wasVoiced = false;
  }
  frame(f) {
    if ((!this.onFrame && !this.cb && !this.interrupt) || this.closed) return;
    let sum = 0;
    for (const x of f) sum += x*x;
    const rms = Math.sqrt(sum / f.length), floor = noiseFloor(this, rms);
    // Speech is louder than a fixed level and than the room's own noise,
    // so steady background noise can still end a turn (docs/VOICE-BENCH.md).
    const voiced = rms > Math.max(0.012, 2.5 * Math.min(floor, 0.02));
    if (this.onFrame) return this.onFrame(f, voiced);
    if (this.interrupt) {
      this.pre.push(f);
      if (this.pre.length > 18) this.pre.shift();
      // Allow brief dips between syllables without accepting isolated clicks.
      // A sustained fan above the absolute trigger is still background noise.
      this.window.push(voiced && rms > this.trigger);
      if (this.window.length > 10) this.window.shift();
      if (this.window.filter(Boolean).length >= 8) this.interrupt(this.pre);
      return;
    }
    if (this.onlevel && (this.levelTick = ((this.levelTick || 0) + 1) % 3) === 0) this.onlevel(rms); // every 60 ms
    if (this.finishing) {
      // Keep a short lead-in while the host decodes. If speech restarts,
      // invalidate the pending final and extend this same recording.
      this.pre.push(f);
      if (this.pre.length > 12) this.pre.shift();
      this.loud = voiced ? this.loud + 1 : 0;
      if (this.loud >= 3) {
        this.frames.push(...this.pre);
        this.finishing = this.candidate = false;
        this.quiet = 0;
        this.onResume();
      }
      return;
    }
    if (!this.frames) {
      this.pre.push(f);
      if (this.pre.length > 12) this.pre.shift();
      this.loud = voiced ? this.loud + 1 : 0;
      if (this.loud >= 3) this.frames = this.pre.slice();
      // Speech over a reply starts at once; one second of nothing means there was none.
      else if (this.onNothing && ++this.idle > 50) this.onNothing();
      return;
    }
    this.frames.push(f);
    // A lone loud frame in a pause is a noise burst, not speech resuming.
    if (!voiced) this.quiet++;
    else if (this.wasVoiced) {
      // A confirmed continuation makes a speculative tail decode obsolete.
      if (this.quiet >= 16) this.onResume?.();
      this.quiet = 0;
    }
    this.wasVoiced = voiced;
    // Give longer instructions room for a pause. Start decoding during the
    // silence, but invalidate that snapshot even for soft trailing sounds.
    const n = this.frames.length;
    if (rms > Math.max(0.004, 2 * Math.min(floor, 0.02))) this.candidate = false;
    if (this.quiet < (n - this.quiet >= 75 ? 48 : 32) && n < (this.maxFrames || 775)) {
      const tail = !voiced && this.quiet === 16 && n - this.quiet >= 13;
      // If frame 40 lands between syllables, use the next voiced frame
      // within 300 ms. Try once and keep the later one/three-second cadence.
      const first = !this.previewed && n >= 40 && n < 55;
      const later = n > 40 && (n - 40) % (n < 500 ? 50 : 150) === 0;
      if (this.preview && (tail || (voiced && (first || later)))) {
        this.previewed = true;
        this.candidate = this.preview(wav(this.frames, this.native ? 16000 : this.ctx.sampleRate), tail) && tail;
      }
      return;
    }
    const cb = this.cb, frames = this.frames, reuse = this.candidate;
    if (n - this.quiet < 13) {
      if (this.onNothing) this.onNothing(); else this.capture(cb, this.preview, this.onResume);
      return;
    }
    if (this.onResume && n + 12 < (this.maxFrames || 775)) {
      this.finishing = true;
      this.pre = [];
      this.loud = 0;
    } else this.pause();
    cb(wav(frames, this.native ? 16000 : this.ctx.sampleRate), reuse);
  }
  // cue plays a quiet tone: 'working' is a soft tick, 'done' two rising notes. Generated, no files.
  cue(kind) {
    if (this.closed) return;
    const notes = kind === 'done' ? [[660, 0], [880, 0.12]] : [[440, 0]];
    for (const [freq, at] of notes) {
      const t = this.ctx.currentTime + at, osc = this.ctx.createOscillator(), gain = this.ctx.createGain();
      osc.frequency.value = freq;
      gain.gain.setValueAtTime(0.0001, t);
      gain.gain.exponentialRampToValueAtTime(0.05, t + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.16);
      osc.connect(gain).connect(this.ctx.destination);
      osc.start(t);
      osc.stop(t + 0.18);
    }
  }
  async play(response, signal) {
    const generation = this.playGeneration;
    await readPCM(response, signal, async pcm => {
      if (this.closed || generation !== this.playGeneration || signal.aborted) return;
      if (!this.native) return this.player.write(pcm, signal);
      // Android owns the playback clock. Native ticks pull at most one
      // frame each. Stop invalidates both this queue and AudioTrack.
      if (this.pending.length >= 12) await new Promise(resolve => { this.writable = resolve; });
      if (!this.closed && generation === this.playGeneration && !signal.aborted) this.pending.push(pcm);
    });
  }
  drain() {
    if (!this.native) return this.player.drain();
    return new Promise(resolve => { this.drains.push(resolve); });
  }
  stopPlaying() {
    this.playGeneration = (this.playGeneration || 0) + 1;
    this.pending.length = 0;
    this.writable?.();
    this.drains.splice(0).forEach(done => done());
    this.writable = null;
    this.player.stop();
  }
  close() {
    if (this.closed) return;
    this.closed = true;
    this.onlost = this.onlevel = null;
    this.pause();
    this.stopPlaying();
    this.stream?.getTracks().forEach(t => t.stop());
    this.source?.disconnect();
    if (this.tap) { this.tap.port.close(); this.tap.disconnect(); }
    this.ctx.close().catch(() => {});
  }
}

// noiseFloor is the quietest 20 ms frame of the last three seconds or so:
// six half-second bins plus the current one. It persists across turns.
export function noiseFloor(state, rms) {
  const b = state.noise ||= {cur: Infinity, n: 0, mins: []};
  b.cur = Math.min(b.cur, rms);
  if (++b.n === 25) {
    b.mins.push(b.cur);
    if (b.mins.length > 6) b.mins.shift();
    b.cur = Infinity;
    b.n = 0;
  }
  return Math.min(b.cur, ...b.mins);
}

export function wav(frames, inputRate) {
  const samples = new Float32Array(frames.reduce((n, f) => n + f.length, 0));
  let offset = 0;
  for (const f of frames) { samples.set(f, offset); offset += f.length; }
  const ratio = inputRate / 16000, count = Math.floor(samples.length / ratio);
  const b = new DataView(new ArrayBuffer(44 + 2 * count));
  const tag = (i, s) => { for (const c of s) b.setUint8(i++, c.charCodeAt(0)); };
  const u16 = (i, n) => b.setUint16(i, n, true), u32 = (i, n) => b.setUint32(i, n, true);
  tag(0, 'RIFF'); u32(4, 36 + 2*count); tag(8, 'WAVE'); tag(12, 'fmt ');
  u32(16, 16); u16(20, 1); u16(22, 1); u32(24, 16000);
  u32(28, 32000); u16(32, 2); u16(34, 16); tag(36, 'data'); u32(40, 2*count);
  for (let i = 0; i < count; i++) {
    const lo = Math.floor(i*ratio), hi = Math.max(lo + 1, Math.floor((i+1)*ratio));
    let v = 0;
    for (let j = lo; j < hi; j++) v += samples[j];
    v = Math.max(-1, Math.min(1, v / (hi-lo)));
    b.setInt16(44 + 2*i, v < 0 ? v * 32768 : v * 32767, true);
  }
  return b.buffer;
}
