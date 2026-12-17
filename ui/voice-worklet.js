// Keep audio processing off the UI thread. Send only mono 20ms blocks; no monitor output.
class RaygentMic extends AudioWorkletProcessor {
  constructor() {
    super();
    this.block = new Float32Array(Math.round(sampleRate / 50));
    this.i = 0;
    this.port.onmessage = ({data}) => {
      this.i = 0; // Never join samples across a mute or a capture transition.
      this.generation = data.enabled ? data.generation : 0;
    };
  }
  process(inputs) {
    if (!this.generation) return true;
    for (const x of inputs[0]?.[0] || []) {
      this.block[this.i++] = x;
      if (this.i === this.block.length) {
        this.port.postMessage({generation: this.generation, frame: this.block}, [this.block.buffer]);
        this.block = new Float32Array(Math.round(sampleRate / 50));
        this.i = 0;
      }
    }
    return true;
  }
}
registerProcessor('raygent-mic', RaygentMic);
