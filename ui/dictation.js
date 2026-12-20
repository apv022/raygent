// One foreground recording. The only destination for recognized text is the
// editable draft. Calls have their own endpointing, playback and turn loop.
import { CallAudio, wav } from '/voice-audio.js';

export function dictation({ field, voiceFetch, micError, fail, inCall, beforeStart }) {
  const button = document.getElementById('dictate');
  const cancel = document.getElementById('dictate-cancel');
  const status = document.getElementById('dictate-status');
  const timer = document.getElementById('dictate-time');
  const form = field.form;
  let current = null;

  function show(phase, message, label) {
    if (phase) form.dataset.dictation = phase;
    else delete form.dataset.dictation;
    status.textContent = message;
    button.title = label;
    button.setAttribute('aria-label', label);
    // Keep keyboard focus on the same button between Start and Stop.
    button.disabled = inCall();
    if (phase === 'starting' || phase === 'transcribing') button.setAttribute('aria-disabled', 'true');
    else button.removeAttribute('aria-disabled');
    document.getElementById('voice').disabled = !!current;
  }

  function discard() {
    if (!current) return;
    const d = current;
    current = null;
    clearTimeout(d.timeout);
    d.controller.abort();
    d.audio.close();
    timer.textContent = '';
    show('', '', 'Dictate message');
  }

  function error(d, err) {
    if (current !== d) return;
    discard();
    fail(err?.status === 409 ? new Error('The voice runner changed. Dictate again on the selected runner.') : err);
  }

  function timeout(d, seconds, message) {
    clearTimeout(d.timeout);
    d.timeout = setTimeout(() => error(d, new Error(message)), seconds * 1000);
  }

  // Stop the microphone even if the worklet stalls. At the limit keep the
  // clip in memory until the owner explicitly transcribes or discards it.
  function limit(d) {
    if (current !== d || d.audio.closed) return;
    clearTimeout(d.timeout);
    d.audio.close();
    show('ready', 'Time limit reached', 'Transcribe recording');
  }

  async function start() {
    if (inCall() || document.hidden || field.disabled || field.readOnly) return;
    let audio;
    try { audio = new CallAudio(); }
    catch (err) { fail(err); return; }
    const d = current = { audio, controller: new AbortController(), frames: [], voiced: 0 };
    const signal = d.controller.signal;
    try {
      beforeStart();
      show('starting', 'Starting microphone…', 'Starting dictation');
      timeout(d, 30, 'Microphone setup timed out. Try again.');
      // A newly loaded WebView may not have observed the service's call yet.
      if (globalThis.RaygentAndroid?.startPhoneCall) {
        const r = await fetch('/api/android/voice-control/status', { cache: 'no-store', signal });
        if (!r.ok) throw new Error('Could not check the phone call. Try again.');
        if ((await r.json()).audio) throw new Error('End the phone call before dictating.');
      }
      const host = await (await voiceFetch('status', { signal })).json();
      if (current !== d) return;
      if (!host.ready) throw new Error(host.error || 'Speech recognition is unavailable on the selected runner.');
      if (!host.binding) throw new Error('Update Raygent on this device before dictating.');
      d.binding = host.binding;
      const seconds = Math.min(45, host.max_seconds > 0 ? host.max_seconds : 16);
      await audio.open();
      if (current !== d) return;
      if (inCall() || document.hidden) { discard(); return; }
      audio.onlost = () => error(d, new Error('Microphone disconnected. Try again.'));
      show('recording', 'Listening', 'Stop and transcribe');
      timer.textContent = '0:00';
      clearTimeout(d.timeout);
      d.timeout = setTimeout(() => limit(d), seconds * 1000);
      audio.record((frame, voiced) => {
        d.frames.push(frame);
        if (voiced) d.voiced++;
        const n = d.frames.length;
        if (n % 50 === 0) timer.textContent = '0:' + String(n / 50).padStart(2, '0');
        if (n >= seconds * 50) limit(d);
      });
    } catch (err) { error(d, micError(err)); }
  }

  async function finish(d) {
    d.audio.close();
    timer.textContent = '';
    show('transcribing', 'Transcribing…', 'Transcribing recording');
    timeout(d, 60, 'Transcription timed out. Try again.');
    try {
      if (d.voiced < 3) throw new Error('No speech detected. Try again.');
      const body = wav(d.frames, d.audio.ctx.sampleRate);
      d.frames = [];
      const response = await voiceFetch('transcribe', {
        method: 'POST', body, signal: d.controller.signal,
        headers: { 'Content-Type': 'audio/wav', 'X-Raygent-Voice-Binding': d.binding },
      });
      const { text } = await response.json();
      if (current !== d) return;
      if (inCall() || document.hidden) { discard(); return; }
      if (typeof text !== 'string' || !text.trim()) throw new Error('No speech detected. Try again.');
      discard();
      // Use the live caret, so edits made while waiting are never overwritten.
      // A range selection has a caret at its active end. Preserve both sides.
      const i = field.selectionDirection === 'backward' ? field.selectionStart : field.selectionEnd;
      const left = field.value.slice(0, i), right = field.value.slice(i);
      const prefix = /\S$/.test(left) && !/^[.,!?;:]/.test(text.trim()) ? ' ' : '';
      const suffix = /^[^\s.,!?;:]/.test(right) ? ' ' : '';
      field.setRangeText(prefix + text.trim() + suffix, i, i, 'end');
      field.dispatchEvent(new Event('input', { bubbles: true }));
      field.focus({ preventScroll: true });
    } catch (err) { error(d, err); }
  }

  button.addEventListener('click', () => {
    if (button.hasAttribute('aria-disabled')) return;
    if (!current) start();
    else finish(current);
  });
  cancel.addEventListener('click', () => { discard(); field.focus({ preventScroll: true }); });
  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape' || !current) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    discard();
    field.focus({ preventScroll: true });
  }, true);
  window.addEventListener('pagehide', discard);
  document.addEventListener('visibilitychange', () => { if (document.hidden) discard(); });
  return {
    get active() { return !!current; },
    discard,
    syncCall() {
      if (inCall()) discard();
      if (!current) button.disabled = inCall();
    },
  };
}
