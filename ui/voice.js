// Voice calls. A call is the open chat with a microphone: same session, same tools.
import { placeKnown } from '/access.js';
import { resumeWork } from '/api-live.js';
import { approvalWords, endWords, sentenceEnd, spokenControl, statusWords, waitingFor } from '/call-words.js';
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
import { renderTimeline } from '/timeline.js';
import { CallAudio } from '/voice-audio.js';

// ---------- voice calls ----------
// Voice is the existing chat, with mic capture and reply audio. The selected Raygent
// host runs the bundled speech engines; the browser/WebView only handles audio I/O.
export const voice = {
  on: false, phase: '', muted: false, heard: '', note: '',
  waiting: false, session: null, audio: null, request: null,
  queue: [], playing: null, // what is still to be said, and the run that is saying it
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

export function voiceParts(text) { return speechParts(text); }

export async function voiceFetch(route, init = {}) {
  const response = await fetch('/api/voice/' + route, { cache: 'no-store', ...init });
  if (!response.ok) {
    const data = await response.json().catch(() => ({}));
    const error = new Error(typeof data.error === 'string' ? data.error : (data.error?.message || data.message || 'Could not reach the voice engine.'));
    error.status = response.status;
    throw error;
  }
  return response;
}

// Check the full runner contract before opening a microphone or offering
// a preset. An older host may report ready while still serving a WAV.
export async function speechStatus(signal) {
  const s = await (await voiceFetch('status', { signal })).json();
  if (!s.ready) throw new Error(s.error || 'The selected Raygent host does not have the voice package.');
  const pack = s.packs?.find(p => p.id === s.selection?.model);
  if (s.playback !== 'pcm16le-24000-v1' || !s.binding ||
      !pack?.voices?.some(v => v.id === s.selection.voice))
    throw new Error('Update Raygent on the selected runner to use Phonon.');
  return s;
}

function abortVoiceRequest() {
  voice.request?.abort();
  voice.request = null;
}

async function startCall() {
  if (voice.on) return;
  reader.stop();
  let audio;
  try { audio = new CallAudio(); }
  catch (err) { fail(err); return; }
  Object.assign(voice, { audio, on: true, phase: 'starting', muted: false, heard: '', note: '', waiting: false, session: state.cur, queue: [], playing: null, seen: state.tl.lastSeq });
  expectReply();
  renderCall();
  const request = voice.request = new AbortController();
  try {
    const status = await speechStatus(request.signal);
    if (voice.audio !== audio) return;
    voice.selection = status.selection;
    voice.binding = status.binding;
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
  hush();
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

// listen opens the microphone for the next turn, or goes back to what is still owed first:
// words waiting to be said, then the reply being worked on. over is a capture that began while
// one of those was pending; nothing pending is given up until real words were understood.
function listen(echo = '', over = false) {
  if (!voice.on) return;
  if (!over && voice.queue.length) { play(); return; }
  if (voice.muted || (voice.waiting && !over)) {
    voice.phase = voice.waiting ? 'thinking' : 'muted';
    voice.partial = '';
    renderCall();
    if (voice.waiting) { allowInterruption(); workingCue(); }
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
        // The same words set it off twice: skip them rather than say them a third time.
        if (voice.queue[0]?.echoed) voice.queue.shift(); else if (voice.queue[0]) voice.queue[0].echoed = true;
        listen();
        return;
      }
      await understood(text);
    } catch (err) {
      if (!current()) return;
      voice.request = null;
      voice.audio.pause();
      if (err?.status === 409) { endCall(); fail(err); return; }
      if (voice.waiting || voice.queue.length) {
        voice.note = `${err.message} Nothing was sent.`;
        listen();
        return;
      }
      if (voice.audio.native) { endCall(); fail(err); return; }
      voice.note = `${err.message} No chat turn was sent. Unmute to speak again.`;
      voice.muted = true;
      listen();
    }
  }, preview, () => {
    if (voice.request !== req) return;
    resetDecode();
    voice.phase = 'listening';
    renderCall();
  }, over ? () => { if (voice.request === req) { resetDecode(); voice.request = null; voice.audio.pause(); listen(); } } : null);
  renderCall();
}

// The microphone stays open while Raygent works, and while it speaks when the browser cancels
// echo. Speech over either becomes a turn of its own; a cough goes back to what was pending.
function allowInterruption() {
  if (voice.muted || !['thinking', 'speaking'].includes(voice.phase)) return;
  const audio = voice.audio;
  audio.monitor(frames => {
    const echo = voice.phase === 'speaking' ? voice.playingText : '';
    stopWorkingCue();
    hush();
    abortVoiceRequest();
    listen(echo, true);
    for (const frame of frames) audio.frame(frame);
  }, voice.phase === 'speaking');
}

// ---------- speaking ----------

// tell puts words in line to be said. Words that arrive while earlier ones are being made into
// sound join the last waiting piece, so a reply plays in few pieces without gaps.
function tell(text, extra = {}) {
  if (!voice.on || !text?.trim()) return;
  const cap = 330;
  for (const part of voiceParts(text)) {
    const last = voice.queue.at(-1);
    if (last && voice.queue.length > 1 && !last.cue && !extra.cue && last.text.length + part.length < cap) last.text += ' ' + part;
    else voice.queue.push({ text: part, ...extra });
  }
  if (voice.playing) voice.playing.wake?.();
  else if (!['listening', 'transcribing', 'starting'].includes(voice.phase)) play();
}

// hush stops the voice and keeps what is unsaid, in case nothing was meant by the interruption.
function hush() {
  const run = voice.playing;
  voice.playing = null;
  run?.abort();
  // A cough can interrupt after the last network frame but before the
  // speaker has played it. Keep only pieces still on the audio clock.
  if (run?.buffered) voice.queue.unshift(...run.buffered);
  if (voice.queue[0]?.cue) voice.queue.shift();
  voice.audio?.stopPlaying();
}

async function play() {
  if (!voice.on || voice.playing || !voice.queue.length) return;
  abortVoiceRequest();
  const audio = voice.audio, run = voice.playing = new AbortController();
  run.buffered = new Set();
  const current = () => voice.on && voice.playing === run;
  audio.pause();
  audio.stopPlaying();
  voice.partial = '';
  voice.phase = 'speaking';
  voice.playingText = voice.queue[0].text;
  renderCall();
  allowInterruption();
  try {
    while (voice.queue.length) {
      const q = voice.queue[0];
      voice.playingText = run.buffered.values().next().value?.text || q.text;
      const response = await voiceFetch('speak', {
        method: 'POST', body: JSON.stringify({ text: q.text, ...voice.selection }),
        headers: { 'Content-Type': 'application/json', 'X-Raygent-Voice-Binding': voice.binding },
        signal: run.signal,
      });
      if (!current()) return;
      await audio.play(response, run.signal);
      if (!current()) return;
      voice.queue.shift();
      run.buffered.add(q);
      const heard = audio.drain().then(() => {
        run.buffered.delete(q);
        if (current()) voice.playingText = run.buffered.values().next().value?.text || voice.queue[0]?.text || '';
      });
      // Start making the next piece while the audio clock is still playing
      // this one, including when more text arrives during the final drain.
      if (!voice.queue.length) {
        await Promise.race([heard, new Promise(wake => { run.wake = wake; })]);
        run.wake = null;
        if (!current()) return;
      }
    }
  } catch (err) {
    if (!current()) return;
    if (err?.status === 409) { endCall(); fail(err); return; }
    run.abort();
    audio.stopPlaying();
    voice.queue = [];
    voice.note = 'Could not play the reply: ' + err.message;
  }
  voice.playing = null;
  audio.pause();
  listen();
}

// ---------- turns ----------

const READ = 2400; // characters of one reply that are read out; the rest is on the screen

// expectReply starts reading at the end of what the chat holds now.
function expectReply() {
  Object.assign(voice, { from: state.tl.items.length, read: new Map(), readChars: 0, made: [], silenced: false, cued: false, toldRetry: false, sent: new Map() });
}

/** understood acts on what the caller said: a control word, or a message for the chat. */
async function understood(text) {
  text = text.trim();
  if (!voice.on) return;
  if (!text) { listen(); return; }
  const audio = voice.audio, id = state.cur, tl = state.tl, chat = !!id && !state.libChat;
  const works = chat && (tl.running || (voice.waiting && voice.session === id)), ask = chat ? waitingFor(tl) : null;
  const word = spokenControl(text), owed = voice.queue.length;
  // answer says something Raygent knows by itself; no message goes to the chat.
  const answer = (words) => {
    if (voice.audio !== audio) return;
    voice.queue = [];
    voice.phase = 'thinking';
    tell(words);
    if (!voice.queue.length) listen();
  };
  voice.heard = `You: ${text}`;
  if (word === 'stop') {
    voice.queue = [];
    if (!works) { if (owed) listen(); else answer('Nothing is running.'); return; }
    voice.phase = 'thinking';
    renderCall();
    try {
      await call('raygent.cancel', { session: id });
      if (voice.audio !== audio) return;
      voice.waiting = false;
      voice.sent.clear();
      stopWorkingCue();
      answer('Stopped.');
    } catch (err) { answer(`I could not stop it. ${err.message}`); }
    return;
  }
  if (word === 'status' && chat && (works || tl.state === 'paused' || tl.liveProcs().length)) {
    if (!works && owed) { listen(); return; } // the answer itself is waiting to be said
    follow();
    const rest = voice.queue.filter((q) => !q.cue);
    answer(statusWords(tl));
    voice.queue.push(...rest); // an unfinished answer goes on after the status
    return;
  }
  if (ask && word === 'yes') { answer('For your safety I only take a yes on the screen. ' + approvalWords(ask.confirm)); return; }
  if (ask && word === 'no') {
    try { await call('raygent.confirm', { session: id, id: ask.confirm.id, answer: 'deny' }); follow(); answer('All right, I will leave that step out.'); }
    catch (err) { answer(err.message); }
    return;
  }
  if (word === 'continue' && chat && tl.state === 'paused' && !works) {
    try {
      expectReply();
      await resumeWork(id);
      Object.assign(voice, { session: id, waiting: true });
      answer('Going on from where it stopped.');
      return;
    } catch (err) { if (!err.missing) { answer(err.message); return; } }
  }
  await said(text);
  // follow makes the call wait for work that was started some other way, by typing for example.
  function follow() { if (works && !voice.waiting) { expectReply(); Object.assign(voice, { session: id, waiting: true, cued: true }); } }
}

/** said sends a message to the open chat; while a task runs it joins that task. */
export async function said(text) {
  text = text.trim();
  if (!voice.on) return;
  if (!text) { listen(); return; }
  const audio = voice.audio, request = requestID();
  const steers = !!state.cur && !state.libChat && (state.tl.running || (voice.waiting && voice.session === state.cur));
  abortVoiceRequest();
  hush();
  audio.pause();
  voice.queue = [];
  voice.silenced = false;
  voice.heard = `You: ${text}`;
  voice.phase = 'thinking';
  stopWorkingCue();
  renderCall();
  try {
    if (!state.cur || state.libChat) {
      const prompt = spokenPrompt(state.libChat ? libraryPrompt(state.libChat.messages, text) : text);
      await placeKnown();
      const out = await call('raygent.start', { ...newTask(prompt), zone: clientZone(), request_id: request });
      if (voice.audio !== audio) return true;
      Object.assign(voice, { session: out.session, waiting: true, seen: 0 });
      expectReply();
      voice.from = 0;
      open(out.session);
    } else {
      if (!steers || !voice.waiting) expectReply();
      if (steers) voice.sent.set(request, spokenPrompt(text));
      Object.assign(voice, { session: state.cur, waiting: true, seen: Math.max(voice.seen || 0, state.tl.lastSeq) });
      await call('raygent.prompt', { session: state.cur, text: spokenPrompt(text), zone: clientZone(), request_id: request });
      if (voice.audio !== audio) return true;
      if (steers && voice.waiting) {
        voice.cued = true;
        tell(waitingFor(state.tl) ? 'Noted. The step on the screen still needs your answer first.' : 'Got it. I will work that in.');
      }
    }
    if (voice.waiting && !voice.playing && voice.phase === 'thinking') { allowInterruption(); workingCue(); }
    return true;
  } catch (err) {
    if (voice.audio !== audio) return false;
    voice.sent.delete(request);
    if (!steers || !state.tl.running) voice.waiting = false;
    fail(err);
    tell("That didn't go through. " + (err?.message || ''));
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
    if (!voice.on || !voice.waiting || voice.cued || voice.phase !== 'thinking') return;
    voice.cued = true;
    if (voice.sounds) {
      voice.audio?.cue('working');
      voice.tick = setInterval(() => { if (voice.on && voice.waiting) voice.audio?.cue('working'); else stopWorkingCue(); }, 2500);
    } else {
      tell("I'm on it. I'll tell you when it's done.", { cue: true });
    }
  }, after);
}

function stopWorkingCue() {
  clearTimeout(voice.cueTimer);
  clearInterval(voice.tick);
  voice.cueTimer = voice.tick = null;
}

// readOut says the finished sentences of the reply that were not said yet. all: nothing more
// will be added to the pieces written so far.
function readOut(all) {
  const items = state.tl.items;
  for (let i = voice.from; i < items.length; i++) {
    const it = items[i];
    if (it.kind !== 'assistant') continue;
    const from = voice.read.get(it.key) || 0;
    if (from >= it.text.length) continue;
    const end = all || i < items.length - 1 ? it.text.length : sentenceEnd(it.text, from);
    if (end <= from) continue;
    voice.read.set(it.key, end);
    if (voice.silenced || voice.readChars > READ) continue;
    const text = speakable(it.text.slice(from, end), READ);
    if (!text) continue;
    voice.cued = true;
    stopWorkingCue();
    voice.readChars += text.length;
    tell(voice.readChars > READ && !text.endsWith('on the screen.') ? text + ' The rest is on the screen.' : text);
  }
}

// voiceSaw reads the open session's events for the reply to what was just said.
export function voiceSaw(id, ev) {
  if (!voice.on || id !== voice.session || ev.seq <= (voice.seen || 0)) return;
  voice.seen = ev.seq;
  const tl = state.tl;
  // A message sent while a task ran is answered by that task, or by the one that follows it.
  if (ev.type === 'pickup') voice.sent.delete(ev.request_id);
  if (ev.type === 'user') for (const [r, t] of voice.sent) if (t === ev.text || voice.sent.size === 1) voice.sent.delete(r);
  if (ev.type === 'waiting' && voice.sent.delete(ev.request_id)) {
    if (!voice.sent.size && !tl.running) voice.waiting = false;
    tell('The work ended before I read your last message. You can send it again from the screen.');
    return;
  }
  if (!voice.waiting) return;
  switch (ev.type) {
    case 'text': readOut(false); return;
    case 'confirm':
      readOut(true);
      stopWorkingCue();
      if (ev.confirm) tell(approvalWords(ev.confirm));
      return;
    case 'retry':
      if (!voice.toldRetry && !voice.silenced) { voice.toldRetry = true; tell('The model is not answering right now. I am trying again.'); }
      return;
    case 'artifact':
      if (ev.artifact) voice.made.push(ev.artifact.title || 'an artifact');
      return;
    case 'tool_start': readOut(true); workingCue(1500); return;
    case 'done': case 'error': break;
    default: return;
  }
  readOut(true);
  if (!voice.sent.size) { voice.waiting = false; stopWorkingCue(); }
  if (voice.sounds) voice.audio?.cue('done');
  // The final text usually came as it was written; a pause or a limit adds a note of its own.
  const reply = tl.items.slice(voice.from).filter((i) => i.kind === 'assistant').map((i) => i.text).join('');
  const read = ev.outcome === 'paused' ? reply.includes((ev.text || '').trim()) : !!reply.trim();
  const words = [voice.silenced && ev.type !== 'error' ? '' : endWords(ev, tl.plan, read), voice.made.length && !voice.silenced ? `I put ${[...new Set(voice.made)].join(' and ')} on the screen.` : ''];
  voice.made = [];
  if (voice.sent.size) voice.readChars = 0;
  tell(words.filter(Boolean).join(' '));
  if (!voice.playing && !voice.queue.length && voice.phase === 'thinking') listen();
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

let interruptID = '';
globalThis.raygentInterrupt = id => {
  const ok = !!id && interruptID === id && phoneCall?.id === id && !document.hidden;
  interruptID = '';
  return ok;
};
$('phone-interrupt').addEventListener('click', () => {
  if (!phoneCall) return;
  interruptID = phoneCall.id;
  globalThis.RaygentAndroid.interruptSpeech(interruptID);
});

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
      $('phone-interrupt').hidden = !bridge.interruptSpeech || phase !== 'Speaking';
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
  hush();
  voice.queue = [];
  listen();
});
