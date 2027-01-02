// Raygent's framed response is PCM16LE, one mono 24 kHz stream. HTTP
// boundaries may split a length, a sample, or span many codec frames.
export const speechRate = 24000;
const maxFrame = 3840, maxBytes = 16 * 1024 * 1024;
const invalid = () => new Error('The speech stream was interrupted or invalid.');

export async function readPCM(response, signal, emit) {
  if (response.headers.get('Content-Type') !== 'application/vnd.raygent.pcm' ||
      response.headers.get('X-Raygent-Sample-Rate') !== String(speechRate) || !response.body)
    throw invalid();
  const reader = response.body.getReader();
  const cancel = () => reader.cancel().catch(() => {});
  signal.addEventListener('abort', cancel, {once: true});
  const header = new Uint8Array(4);
  let frame = null, used = 0, received = 0, ended = false;
  try {
    while (!signal.aborted) {
      const {done, value} = await reader.read();
      if (done) {
        if (!ended) throw invalid();
        return;
      }
      for (let i = 0; i < value.length && !signal.aborted;) {
        if (ended) throw invalid();
        const target = frame || header;
        const n = Math.min(target.length - used, value.length - i);
        target.set(value.subarray(i, i+n), used);
        i += n;
        used += n;
        if (used !== target.length) continue;
        used = 0;
        if (frame) {
          await emit(frame);
          frame = null;
        } else {
          const size = new DataView(header.buffer).getUint32(0, true);
          if (!size) {
            if (!received) throw invalid();
            ended = true;
          } else {
            received += size;
            if (size % 2 || size > maxFrame || received > maxBytes) throw invalid();
            frame = new Uint8Array(size);
          }
        }
      }
    }
  } finally {
    signal.removeEventListener('abort', cancel);
    if (!ended || signal.aborted) cancel();
    reader.releaseLock();
  }
}

// Schedule against the device's audio clock. Keep at most about a second
// queued and preserve the same clock across pieces of a longer reply.
export class PCMPlayer {
  constructor(ctx) {
    this.ctx = ctx;
    this.sources = new Map();
    this.startup = [];
    this.next = 0;
  }
  async write(pcm, signal) {
    const ctx = this.ctx;
    while (this.sources.size && (this.sources.size >= 24 || this.next - ctx.currentTime > 1) && !signal.aborted)
      await this.sources.values().next().value.done;
    if (signal.aborted) return;
    // The second block can be late on a cold worker. Wait for three
    // blocks (or the end of a short piece) before starting a new clock.
    // Bound the wait by data, not a fixed delay on a fast runner.
    if (this.next <= ctx.currentTime && this.startup.length < 2) {
      this.startup.push(pcm);
      return;
    }
    this.flushStartup();
    this.schedule(pcm);
  }
  flushStartup() {
    for (const pending of this.startup) this.schedule(pending);
    this.startup.length = 0;
  }
  schedule(pcm) {
    const ctx = this.ctx;
    const buf = ctx.createBuffer(1, pcm.length / 2, speechRate);
    const data = buf.getChannelData(0), view = new DataView(pcm.buffer, pcm.byteOffset, pcm.byteLength);
    for (let i = 0; i < data.length; i++) data[i] = view.getInt16(i * 2, true) / 32768;
    const src = ctx.createBufferSource();
    src.buffer = buf;
    src.connect(ctx.destination);
    let end;
    const done = new Promise(resolve => { end = resolve; });
    src.onended = () => {
      if (this.sources.delete(src)) { src.disconnect(); end(); }
    };
    this.sources.set(src, {done, end});
    const at = this.next > ctx.currentTime ? this.next : ctx.currentTime + 0.01;
    this.next = at + data.length / speechRate;
    src.start(at);
  }
  async drain() {
    this.flushStartup();
    if (this.sources.size) await Array.from(this.sources.values()).at(-1).done;
  }
  stop() {
    for (const [src, {end}] of this.sources) {
      src.onended = null;
      try { src.stop(); } catch {}
      src.disconnect();
      end();
    }
    this.startup.length = 0;
    this.sources.clear();
    this.next = 0;
  }
}
