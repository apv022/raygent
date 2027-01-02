// Play a reply or voice preview without opening a microphone.
import { speechParts } from '/lib.js';
import { PCMPlayer, readPCM } from '/pcm.js';

export class ReadAloud {
  constructor(fetchSpeech, split = speechParts, prepare = async () => '') {
    this.split = split;
    this.prepare = prepare;
    this.fetchSpeech = fetchSpeech;
    this.key = null;
    this.onchange = null;
  }
  get playing() { return this.key !== null; }
  stop() {
    this.request?.abort();
    this.request = null;
    this.audio?.stop();
    this.audio = null;
    this.ctx?.close().catch(() => {});
    this.ctx = null;
    if (this.key !== null) { this.key = null; this.onchange?.(); }
  }
  async play(key, text) {
    this.stop();
    const req = this.request = new AbortController();
    this.key = key;
    this.onchange?.();
    try {
      // Resume on the initiating gesture, before awaiting the runner.
      const Context = globalThis.AudioContext || globalThis.webkitAudioContext;
      if (!Context) throw new Error('Audio playback is unavailable in this browser.');
      const ctx = this.ctx = new Context();
      const audio = this.audio = new PCMPlayer(ctx);
      await ctx.resume();
      if (req.signal.aborted) return;
      const status = await this.prepare(req.signal);
      for (const part of this.split(text)) {
        if (req.signal.aborted) return;
        const response = await this.fetchSpeech(part, req.signal, status);
        if (req.signal.aborted) return;
        await readPCM(response, req.signal, pcm => audio.write(pcm, req.signal));
      }
      await audio.drain();
    } catch (err) {
      if (!req.signal.aborted) throw err;
    } finally {
      if (this.request === req) this.stop();
    }
  }
}
