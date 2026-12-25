// ReadAloud plays one assistant reply through the voice host's selected engine, outside any call.
// It plays through an audio element, so it keeps going when the tab is in the background, and it
// never opens the microphone.
import { speechParts } from '/lib.js';

export class ReadAloud {
  constructor(fetchSpeech, split = speechParts, prepare = async () => '') {
    this.split = split;
    this.prepare = prepare;
    this.fetchSpeech = fetchSpeech; // (text, signal, binding) => Promise<ArrayBuffer of WAV>
    this.key = null;
    this.onchange = null;
  }
  get playing() { return this.key !== null; }
  stop() {
    this.request?.abort();
    this.request = null;
    if (this.el) { this.el.pause(); this.el.removeAttribute('src'); this.el = null; }
    if (this.url) { URL.revokeObjectURL(this.url); this.url = null; }
    if (this.key !== null) { this.key = null; this.onchange?.(); }
  }
  // play reads text aloud; key names the reply so the screen can show which one is playing.
  async play(key, text) {
    this.stop();
    const req = this.request = new AbortController();
    this.key = key;
    this.onchange?.();
    try {
      const binding = await this.prepare(req.signal);
      if (this.request !== req) return;
      const parts = this.split(text);
      // Fetch the next part while this one plays, so long replies have no gap between parts.
      let next = parts.length ? this.fetchSpeech(parts[0], req.signal, binding) : null;
      for (let i = 0; i < parts.length && this.request === req; i++) {
        const bytes = await next;
        next = i + 1 < parts.length ? this.fetchSpeech(parts[i + 1], req.signal, binding) : null;
        next?.catch(() => {});
        if (this.request !== req) return;
        await this.playWav(bytes, req);
      }
    } finally {
      if (this.request === req) { this.request = null; this.stop(); }
    }
  }
  playWav(bytes, req) {
    return new Promise((resolve, reject) => {
      if (this.url) URL.revokeObjectURL(this.url);
      this.url = URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }));
      const el = this.el = new Audio(this.url);
      el.onended = () => resolve();
      el.onerror = () => reject(new Error('This browser could not play the reply audio.'));
      req.signal.addEventListener('abort', () => resolve(), { once: true });
      el.play().catch(reject);
    });
  }
}
