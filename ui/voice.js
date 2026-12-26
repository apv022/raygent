// Voice calls. A call is the open chat with a microphone: same session, same tools.
import { curMode, open } from '/chat.js';
import { clientZone, newTask } from '/coder.js';
import { requestID } from '/composer.js';
import { dictation } from '/dictation.js';
import { toast } from '/kit/kit.js';
import { agentName, libraryPrompt, speakable, speechParts, spokenPrompt } from '/lib.js';
import { reader } from '/readaloud.js';
import { loadSettings, showAgentIcon } from '/settings.js';
import { call } from '/sol.js';
import { $, $app, $text, fail, state } from '/state.js';
import { renderTimeline, turns } from '/timeline.js';
import { CallAudio } from '/voice-audio.js';

// ---------- voice calls ----------
// Voice is the existing chat, with mic capture and reply audio. The selected Raygent
// host runs the bundled speech engines; the browser/WebView only handles audio I/O.
export const voice = {
  on: false, phase: '', muted: false, heard: '', note: '',
  waiting: false, session: null, afterSeq: 0, toldConfirm: false, audio: null, request: null,
  sounds: localStorage.getItem('raygent.callSounds') === 'on', focus: localStorage.getItem('raygent.callView') !== 'bar', cued: false, cueTimer: null, tick: null,
};

const PHASE = { starting: 'Starting call…', listening: 'Listening', transcribing: 'Transcribing…', thinking: ' is thinking', speaking: ' is speaking', muted: 'Muted' };
// setLevel moves the avatar's ring with the microphone while listening; written straight to
// a CSS variable (no re-render), at most once a frame.
let levelShown = -1;
function setLevel(rms) {
  const v = Math.min(1, Math.round(Math.sqrt(Math.max(0, rms) / 0.15) * 20) / 20);
  if (v === levelShown) return;
  levelShown = v;
  $('call-avatar').style.setProperty('--level', String(v));
}

function renderCall() {
  dictating.syncCall();
  const box = $('call');
  box.hidden = !voice.on;
  $app.dataset.call = voice.on ? 'on' : 'off';
  box.dataset.phase = voice.phase;
  box.dataset.muted = String(voice.muted);
  const phase = PHASE[voice.phase] || '';
  $('call-phase').textContent = phase.startsWith(' ') ? agentName(state.settings) + phase : phase;
  const previewing = voice.partial && ['listening', 'transcribing'].includes(voice.phase);
  $('call-heard').textContent = previewing ? `Hearing: ${voice.partial}…` : voice.heard;
  $('call-note').textContent = voice.note;
  $('call-mute').textContent = voice.muted ? 'Unmute' : 'Mute';
  $('call-mute').disabled = voice.phase === 'starting';
  $('call-mute').setAttribute('aria-pressed', String(voice.muted));
  $('call-quiet').hidden = voice.phase !== 'speaking';
  const bg = $('call-background');
  bg.hidden = !!voice.nativeCall || !globalThis.RaygentAndroid?.backgroundVoice || voice.phase === 'starting';
  bg.disabled = !!voice.backgroundPending;
  bg.setAttribute('aria-pressed', String(!!voice.background));
  bg.textContent = voice.background ? 'Background on' : voice.backgroundPending ? 'Connecting…' : 'Keep call in background';
  $app.dataset.callView = voice.focus ? 'focus' : 'bar';
  $('call-view').setAttribute('aria-pressed', String(voice.focus));
  $('call-view').textContent = voice.focus ? 'Show chat' : 'Focus';
  if (voice.phase !== 'listening') setLevel(0);
  showAgentIcon();
  $('call-sounds').setAttribute('aria-pressed', String(voice.sounds));
  $('call-sounds').textContent = voice.sounds ? 'Sounds on' : 'Sounds off';
  $('voice').setAttribute('aria-label', voice.on ? 'End voice call' : 'Start a voice call');
}

export function usesKokoro() {
  return localStorage.getItem('raygent.voice') === 'kokoro';
}

export function voiceParts(text) {
  return speechParts(text, usesKokoro());
}

export async function voiceFetch(route, init = {}) {
  if (route === 'speak' && usesKokoro()) {
    init.body = JSON.stringify({...JSON.parse(init.body), engine: 'kokoro'});
  }
  const response = await fetch('/api/voice/' + route, { cache: 'no-store', ...init });
  if (!response.ok) {
    const data = await response.json().catch(() => ({}));
    const error = new Error(typeof data.error === 'string' ? data.error : (data.error?.message || data.message || 'Could not reach the voice engine.'));
    error.status = response.status;
    throw error;
  }
  return response;
}

function abortVoiceRequest() {
  voice.finishLead?.('');
  voice.finishLead = null;
  voice.request?.abort();
  voice.request = null;
}

async function startCall() {
  if (voice.on) return;
  reader.stop();
  let audio;
  try { audio = new CallAudio(); }
  catch (err) { fail(err); return; }
  Object.assign(voice, { audio, on: true, phase: 'starting', muted: false, heard: '', note: '', waiting: false, session: state.cur });
  renderCall();
  const request = voice.request = new AbortController();
  try {
    const status = await (await voiceFetch('status', { signal: request.signal })).json();
    if (voice.audio !== audio) return;
    if (!status.ready) throw new Error(status.error || 'The selected Raygent host does not have the voice package.');
    if (usesKokoro() && !status.kokoro) throw new Error('Install Kokoro on the runner or choose Piper in Settings.');
    voice.binding = status.binding || '';
    if (status.max_seconds >= 45) audio.maxFrames = 2225; // older hosts accept only 16 s
    await audio.open();
    if (voice.audio !== audio) return;
    voice.request = null;
    if (globalThis.RaygentAndroid) voice.note = 'Speech is processed on your paired Raygent host.';
    audio.onlevel = (rms) => { if (voice.audio === audio && voice.phase === 'listening') setLevel(rms); };
    audio.onlost = () => {
      if (voice.audio !== audio) return;
      endCall();
      fail(new Error('Microphone disconnected. Check your input and start a new call.'));
    };
    if (globalThis.RaygentAndroid?.nativeAudio?.()) {
      voice.nativeCall = true;
      requestBackground();
    } else listen();
  } catch (err) {
    if (voice.audio !== audio) return;
    endCall();
    fail(micError(err));
  }
}

// micError says which step failed when getUserMedia refuses, and keeps the browser's own words.
function micError(err) {
  if (err?.name === 'NotAllowedError') return new Error('Microphone access is blocked. Allow it for Raygent and try again.');
  if (['NotReadableError', 'NotFoundError', 'OverconstrainedError', 'AbortError'].includes(err?.name))
    return new Error(`The microphone could not start (${err.name}: ${err.message}). Close other apps that use it and try again.`);
  return err;
}

function stopBackgroundVoice() {
  clearTimeout(voice.backgroundTimeout);
  if (voice.background || voice.backgroundPending) globalThis.RaygentAndroid?.backgroundVoice?.(false);
  voice.background = voice.backgroundPending = false;
}

$('call-background').addEventListener('click', () => {
  if (!voice.on || voice.backgroundPending) return;
  if (voice.background) { stopBackgroundVoice(); voice.note = ''; }
  else {
    requestBackground();
  }
  renderCall();
});

function requestBackground() {
  voice.backgroundPending = true;
  voice.backgroundTimeout = setTimeout(() => globalThis.raygentBackgroundReady(false), 5000);
  globalThis.RaygentAndroid.backgroundVoice(true);
}

globalThis.raygentNativeTick = (...args) => voice.background ? voice.audio?.nativeTick(...args) : null;
globalThis.raygentWantsBackground = () => voice.on && voice.backgroundPending && !document.hidden;
globalThis.raygentBackgroundReady = ok => {
  if (!voice.on || !voice.backgroundPending) return;
  clearTimeout(voice.backgroundTimeout);
  if (ok) {
    voice.backgroundPending = false;
    voice.background = true;
    voice.note = 'Background call active. Use the notification to return or hang up.';
  } else {
    stopBackgroundVoice();
    voice.note = 'Background calling unavailable. Check microphone and notification permissions.';
  }
  if (voice.nativeCall) {
    if (ok) voice.audio.useNative();
    listen();
  }
  renderCall();
};

export function endCall() {
  stopBackgroundVoice();
  stopWorkingCue();
  abortVoiceRequest();
  voice.audio?.close();
  Object.assign(voice, { audio: null, nativeCall: false, on: false, phase: '', waiting: false, partial: '', heard: '', note: '' });
  renderCall();
}

globalThis.addEventListener('pagehide', () => { if (voice.on) endCall(); });
document.addEventListener('visibilitychange', () => {
  if (!voice.on) return;
  if (document.hidden && globalThis.RaygentAndroid && !voice.background) endCall();
  else if (!document.hidden && voice.audio.ctx.state === 'suspended') voice.audio.ctx.resume().catch(() => {});
});

// The native app calls this when it goes to the background.
globalThis.raygentEndVoice = () => {
  dictating.discard();
  if (voice.on && (voice.nativeCall || voice.phase !== 'starting')) endCall();
};

function listen(echo = '') {
  if (!voice.on) return;
  if (voice.muted || voice.waiting) {
    voice.phase = voice.waiting ? 'thinking' : 'muted';
    renderCall();
    return;
  }
  voice.partial = '';
  voice.phase = 'listening';
  // Each continuation owns a new signal. A late response from a cancelled
  // decode must not clear the next request's busy flag or publish text.
  let req = voice.request = new AbortController();
  let pending, busy = false;
  const decode = (wav, partial = false) => voiceFetch('transcribe', {
    method: 'POST', body: wav, headers: { 'Content-Type': 'audio/wav', 'X-Raygent-Preview': partial ? '1' : '0', 'X-Raygent-Voice-Binding': voice.binding }, signal: req.signal,
  }).then(r => r.json());
  // Transcribing has no side effect, so a final that failed in transit
  // (dropped connection, busy or restarting host) is retried once with the
  // same audio. The chat turn itself is still sent exactly once, by said().
  async function finalDecode(wav, current) {
    try { return await decode(wav); }
    catch (err) {
      if (!current() || !(err?.name === 'TypeError' || [502, 503, 504].includes(err?.status))) throw err;
      await new Promise(resolve => setTimeout(resolve, 700));
      if (!current()) throw err;
      return decode(wav);
    }
  }
  function resetDecode() {
    req.abort();
    req = voice.request = new AbortController();
    pending = null;
    busy = false;
  }
  function preview(wav, tail) {
    if (voice.request !== req || (busy && !tail)) return false;
    // A pause offers a full-quality decode while endpointing continues.
    // Free the runner's single slot even if its display preview is slow.
    if (busy) resetDecode();
    busy = true;
    const at = req;
    pending = decode(wav, !tail).catch(() => null).then(out => {
      if (voice.request !== at) return null;
      busy = false;
      if (voice.phase === 'listening' && out?.text?.trim()) {
        voice.partial = out.text.trim();
        renderCall();
      }
      return out;
    });
    return true;
  }
  voice.audio.capture(async (wav, reuse) => {
    if (voice.request !== req) return;
    // A display-only partial (or obsolete tail) cannot satisfy this final.
    // Cancel it immediately rather than waiting for its decoder timeout.
    if (!reuse && busy) resetDecode();
    const at = req;
    const current = () => voice.request === at;
    voice.phase = 'transcribing';
    voice.note = '';
    renderCall();
    try {
      const last = await pending;
      if (!current()) return;
      let out = last;
      if (!reuse || !last?.text?.trim()) {
        busy = true;
        const final = finalDecode(wav, current).finally(() => { if (current()) busy = false; });
        pending = final.catch(() => null);
        out = await final;
      }
      if (!current()) return;
      voice.request = null;
      const text = out.text || '';
      // Only suppress an overlapping playback fragment, never a regular turn.
      const words = s => s.toLowerCase().match(/[a-z0-9]+/g) || [];
      const heard = words(text);
      if (echo && heard.length >= 3 && (' ' + words(echo).join(' ') + ' ').includes(' ' + heard.join(' ') + ' ')) {
        listen();
        return;
      }
      await said(text);
    } catch (err) {
      if (!current()) return;
      voice.request = null;
      voice.audio.pause();
      if (voice.audio.native || err?.status === 409) { endCall(); fail(err); return; }
      voice.note = `${err.message} No chat turn was sent. Unmute to speak again.`;
      voice.muted = true;
      listen();
    }
  }, preview, () => {
    if (voice.request !== req) return;
    resetDecode();
    voice.phase = 'listening';
    renderCall();
  });
  renderCall();
}

// Listen over generation and playback with browser echo cancellation.
// Preserve the trigger frames and leave running tools and approvals alone.
function allowInterruption() {
  if (voice.muted || voice.toldConfirm || !['thinking', 'speaking'].includes(voice.phase)) return;
  const audio = voice.audio;
  audio.monitor(frames => {
    const echo = voice.phase === 'speaking' ? voice.playingText : '';
    stopWorkingCue();
    voice.waiting = false;
    abortVoiceRequest();
    audio.stopPlaying();
    listen(echo);
    for (const frame of frames) audio.frame(frame);
  }, voice.phase === 'speaking');
}

async function speak(text, lead = false) {
  if (!voice.on) return;
  if (!text) { listen(); return; }
  abortVoiceRequest();
  const audio = voice.audio;
  audio.pause();
  audio.stopPlaying();
  voice.playingText = text;
  voice.phase = 'speaking';
  renderCall();
  const req = voice.request = new AbortController();
  const remainder = lead ? new Promise(resolve => { voice.finishLead = resolve; }) : null;
  allowInterruption();
  try {
    // Split long replies at word boundaries; cap each request by UTF-8 worst case.
    const parts = voiceParts(text);
    const fetchPart = (part) => voiceFetch('speak', {
      method: 'POST', body: JSON.stringify({text: part}),
      headers: { 'Content-Type': 'application/json', 'X-Raygent-Voice-Binding': voice.binding }, signal: req.signal,
    }).then((r) => r.arrayBuffer());
    // Synthesize the next part while this one plays.
    let next = parts.length ? fetchPart(parts[0]) : null;
    for (let i = 0; i < parts.length && voice.request === req; i++) {
      const bytes = await next;
      if (voice.request !== req) return;
      if (remainder && i === 0) {
        // Wait for the final text and play the opening sentence concurrently.
        // Prefetch the rest once the host finishes synthesizing the opening.
        const tail = remainder.then(rest => {
          if (!rest || voice.request !== req) return;
          parts.push(...voiceParts(rest));
          if (parts.length > 1) return fetchPart(parts[1]);
        });
        tail.catch(() => {});
        await audio.play(bytes);
        next = await tail;
        continue;
      }
      next = i + 1 < parts.length ? fetchPart(parts[i + 1]) : null;
      next?.catch(() => {});
      if (voice.request === req) await audio.play(bytes);
    }
  } catch (err) {
    if (voice.request === req && err?.status === 409) {
      endCall();
      fail(err);
    } else if (voice.request === req) voice.note = 'Could not play the reply: ' + err.message;
  } finally {
    if (voice.request === req) {
      voice.finishLead = null;
      voice.request = null;
      audio.pause();
      listen();
    }
  }
}

export async function said(text) {
  text = text.trim();
  if (!voice.on) return;
  if (!text) { listen(); return; }
  const audio = voice.audio;
  abortVoiceRequest();
  audio.pause();
  audio.stopPlaying();
  voice.heard = `You: ${text}`;
  voice.phase = 'thinking';
  voice.toldConfirm = false;
  voice.lead = '';
  voice.silenced = false;
  voice.cued = false;
  stopWorkingCue();
  renderCall();
  try {
    if (!state.cur || state.libChat) {
      const prompt = spokenPrompt(state.libChat ? libraryPrompt(state.libChat.messages, text) : text);
      const out = await call('raygent.start', { ...newTask(prompt), zone: clientZone(), request_id: requestID() });
      if (voice.audio !== audio) return true;
      Object.assign(voice, { session: out.session, afterSeq: 0, waiting: true });
      open(out.session);
    } else {
      Object.assign(voice, { session: state.cur, afterSeq: state.tl.lastSeq, waiting: true });
      await call('raygent.prompt', { session: state.cur, text: spokenPrompt(text), zone: clientZone(), request_id: requestID() });
    }
    if (voice.waiting && voice.phase === 'thinking') allowInterruption();
    workingCue();
    return true;
  } catch (err) {
    if (voice.audio !== audio) return false;
    voice.waiting = false;
    fail(err);
    speak("That didn't go through. " + (err?.message || ''));
    return false;
  }
}

// workingCue lets the caller know long work has started: after a pause with no reply (sooner
// once a tool runs), a quiet repeating tick if sounds are on, otherwise one short spoken line.
// Once per turn, and never while the reply itself is playing.
function workingCue(after = 6000) {
  if (!voice.on || !voice.waiting || voice.cued) return;
  clearTimeout(voice.cueTimer);
  voice.cueTimer = setTimeout(() => {
    if (!voice.on || !voice.waiting || voice.cued) return;
    voice.cued = true;
    if (voice.sounds) {
      voice.audio?.cue('working');
      voice.tick = setInterval(() => { if (voice.on && voice.waiting) voice.audio?.cue('working'); else stopWorkingCue(); }, 2500);
    } else {
      speak("I'm on it. I'll tell you when it's done.");
    }
  }, after);
}

function stopWorkingCue() {
  clearTimeout(voice.cueTimer);
  clearInterval(voice.tick);
  voice.cueTimer = voice.tick = null;
}

// voiceSaw reads the open session's events for the reply to what was just said.
export function voiceSaw(id, ev) {
  if (!voice.on || !voice.waiting || id !== voice.session || ev.seq <= voice.afterSeq) return;
  if (ev.type === 'text' && !voice.lead && !voice.silenced && !voice.toldConfirm && voice.phase === 'thinking') {
    // A complete plain first sentence is stable across Markdown rendering.
    // Avoid speaking unfinished links, code, tables or artifact payloads.
    const item = state.tl.items.at(-1);
    const first = item?.kind === 'assistant' && item.text.match(/^\s*([^.!?\n`[\]<>|#~$]{15,200}[.!?])\s/);
    const opening = first && speakable(first[1]);
    if (opening && !first[1].includes('://') && !/[*_]/.test(opening) && voiceParts(opening).length === 1) {
      voice.lead = opening;
      voice.cued = true;
      stopWorkingCue();
      speak(voice.lead, true);
    }
    return;
  }
  if (ev.type === 'confirm' && !voice.toldConfirm) {
    voice.toldConfirm = true;
    speak('Raygent is waiting for you to approve a step on the screen.');
    return;
  }
  if (ev.type === 'tool_start') { workingCue(1500); return; }
  if (ev.type !== 'done' && ev.type !== 'error') return;
  voice.waiting = false;
  stopWorkingCue();
  if (voice.sounds) voice.audio?.cue('done');
  const ts = turns(state.tl.items);
  const t = ts[ts.length - 1];
  let text = t ? t.parts.filter((p) => p.kind === 'assistant').map((p) => p.text).join('\n\n') : '';
  text = speakable(text);
  const made = t ? t.parts.filter((p) => p.kind === 'artifact').map((p) => p.ref.title || 'an artifact') : [];
  if (made.length) text += ` I put ${made.join(' and ')} on the screen.`;
  if (ev.type === 'error') text = `That stopped with an error. ${ev.text || ''}`;
  text = text.trim();
  if (voice.silenced && ev.type !== 'error') { listen(); return; }
  if (voice.finishLead) {
    const finish = voice.finishLead;
    voice.finishLead = null;
    voice.playingText = text;
    finish(text.startsWith(voice.lead) ? text.slice(voice.lead.length).trim() : text);
  } else speak(text);
}

// The service owns a hands-free call. A new renderer can observe and end
// that generation, but cannot restore recording or resend a spoken turn.
export let phoneCall = null, phoneIntent = '', phoneStop = '', checkingPhone = false;
export const dictating = dictation({
  field: $text, voiceFetch, micError, fail,
  inCall: () => voice.on || !!phoneCall,
  beforeStart: () => reader.stop(),
});

globalThis.raygentPhoneIntent = runner => {
  const ok = !!runner && runner === phoneIntent && !dictating.active && !voice.on && !phoneCall && !state.cur &&
    curMode() === 'chat' && !document.hidden && state.settings?.host === runner && !state.settings.host_auto;
  phoneIntent = '';
  return ok;
};

globalThis.raygentPhoneStop = id => {
  const ok = !!id && phoneStop === id && phoneCall?.id === id;
  phoneStop = '';
  return ok;
};

async function observePhone() {
  const bridge = globalThis.RaygentAndroid;
  if (!bridge?.startPhoneCall || checkingPhone || document.hidden) return;
  checkingPhone = true;
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 3000);
  try {
    const r = await fetch('/api/android/voice-control/status', {cache:'no-store', signal:controller.signal});
    if (!r.ok) throw new Error();
    const data = await r.json();
    phoneCall = data.audio && data.control_connected ? data : null;
    dictating.syncCall();
    $('phone-call').hidden = !phoneCall;
    $('phone-rejoin').hidden = true;
    if (phoneCall) {
      const name = state.settings?.host === data.runner ? state.settings.host_name : '';
      const phase = bridge.phonePhase?.(data.id) || (data.busy ? 'Waiting for reply' : 'Call active');
      $('phone-phase').textContent = phase + ' · ' + (name || data.runner);
      $('phone-chat').hidden = !data.chat || state.cur === data.chat;
    }
  } catch {
    if (phoneCall) {
      $('phone-phase').textContent = 'Connection lost. Check the call notification.';
      $('phone-rejoin').hidden = false;
      $('phone-chat').hidden = true;
    }
  } finally { clearTimeout(timeout); checkingPhone = false; }
}

$('phone-rejoin').addEventListener('click', observePhone);
$('phone-stop').addEventListener('click', () => {
  if (!phoneCall) return;
  phoneStop = phoneCall.id;
  globalThis.RaygentAndroid.stopPhoneCall(phoneStop);
});

$('phone-chat').addEventListener('click', () => {
  if (phoneCall?.chat) open(phoneCall.chat);
});

document.addEventListener('visibilitychange', observePhone);
if (globalThis.RaygentAndroid?.startPhoneCall) {
  observePhone();
  setInterval(observePhone, 1000);
}

$('voice').addEventListener('click', async () => {
  if (dictating.active) return;
  if (voice.on) { endCall(); return; }
  if (phoneCall) { $('phone-stop').focus(); return; }
  if (globalThis.RaygentAndroid?.startPhoneCall && !state.cur && curMode() === 'chat') {
    await loadSettings(false);
    if (state.cur || dictating.active || voice.on || phoneCall || curMode() !== 'chat') return;
    if (!state.settings?.host || state.settings.host_auto) {
      toast('Choose a paired runner for a hands-free call.');
      $('runner-chip').click();
      return;
    }
    reader.stop();
    phoneIntent = state.settings.host;
    globalThis.RaygentAndroid.startPhoneCall(phoneIntent);
    return;
  }
  startCall();
});

$('call-end').addEventListener('click', endCall);
$('call-view').addEventListener('click', () => {
  voice.focus = !voice.focus;
  localStorage.setItem('raygent.callView', voice.focus ? 'focus' : 'bar');
  renderCall();
  if (!voice.focus) renderTimeline(true);
});

$('call-sounds').addEventListener('click', () => {
  voice.sounds = !voice.sounds;
  localStorage.setItem('raygent.callSounds', voice.sounds ? 'on' : 'off');
  if (!voice.sounds) stopWorkingCue();
  renderCall();
});

$('call-mute').addEventListener('click', () => {
  voice.muted = !voice.muted;
  if (voice.muted) {
    voice.audio?.pause();
    if (voice.phase === 'listening' || voice.phase === 'transcribing') { abortVoiceRequest(); listen(); }
    else renderCall();
  } else {
    voice.note = '';
    if (voice.phase === 'muted') listen(); else { allowInterruption(); renderCall(); }
  }
});

$('call-quiet').addEventListener('click', () => {
  if (voice.waiting) voice.silenced = true;
  voice.audio?.pause();
  abortVoiceRequest();
  voice.audio?.stopPlaying();
  listen();
});
