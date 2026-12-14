// Desktop speech input for voice calls, from the browser's Web Speech API. Audio is only ever
// handled by the browser. Chrome's recognizer normally sends audio to its maker's servers, so
// it is used only when it can be forced on-device (processLocally, checked with available())
// or when the person opts in. No audio or words are stored, logged or sent by Raygent.

export const recognitionCtor = (g) => g.SpeechRecognition || g.webkitSpeechRecognition || null;

/**
 * pickEngine says what this browser can do for a call:
 *  local  recognition that runs on this computer (processLocally is available for the language)
 *  optin  a recognizer exists but may use a remote service: needs the person's yes (cloudOk)
 *  cloud  the same, already allowed
 *  none   no recognizer; calls stay typed
 */
export async function pickEngine(g, lang, cloudOk) {
  const SR = recognitionCtor(g);
  if (!SR) return { kind: 'none', why: "This browser has no speech recognition, so calls are typed." };
  if (typeof SR.available === 'function') {
    try {
      const a = await SR.available({ langs: [lang], processLocally: true });
      if (a === 'available') return { kind: 'local', why: 'Speech is recognized on this computer.' };
    } catch { /* an older shape of the API: not provably local */ }
  }
  if (cloudOk) return { kind: 'cloud', why: "Speech goes to this browser's speech service, which may send audio to its maker." };
  return { kind: 'optin', why: "This browser can't prove speech stays on this computer. You can allow its speech service, or type." };
}

/**
 * recognitionError classifies a SpeechRecognition error code. quiet: nothing heard, listen
 * again. fatal: end the voice input and say why (the call stays typed).
 */
export function recognitionError(code) {
  switch (code) {
    case 'no-speech': case 'aborted': return { kind: 'recognizer', quiet: true, text: '' };
    case 'not-allowed': return { kind: 'permission', fatal: true, text: 'The microphone is blocked for this page. Allow it in the browser (the lock icon by the address), or type.' };
    case 'service-not-allowed': return { kind: 'permission', fatal: true, text: "The browser won't let this page use its speech service. Type instead." };
    case 'audio-capture': return { kind: 'capture', fatal: true, text: 'No microphone was found, or another app has it. Check the input device, or type.' };
    case 'network': return { kind: 'recognizer', fatal: true, text: "The browser's speech service couldn't be reached. Type instead." };
    case 'language-not-supported': return { kind: 'recognizer', fatal: true, text: "The recognizer doesn't support this language. Type instead." };
    default: return { kind: 'recognizer', text: `Speech recognition stopped (${code || 'unknown'}).` };
  }
}

/**
 * hear starts one recognition. Handlers: onSpeech (the person began talking: barge-in),
 * onPartial(text), onFinal(text), onError(code), onEnd(). Returns { stop } which aborts and
 * releases the microphone.
 */
export function hear(g, kind, lang, h) {
  const SR = recognitionCtor(g);
  const r = new SR();
  r.lang = lang;
  r.interimResults = true;
  r.continuous = false;
  r.maxAlternatives = 1;
  if (kind === 'local') r.processLocally = true;
  let done = false;
  const finish = () => { if (!done) { done = true; h.onEnd?.(); } };
  r.onspeechstart = () => h.onSpeech?.();
  r.onresult = (e) => {
    let text = '', final = false;
    for (let i = e.resultIndex; i < e.results.length; i++) {
      text += e.results[i][0].transcript;
      if (e.results[i].isFinal) final = true;
    }
    if (final) h.onFinal?.(text); else h.onPartial?.(text);
  };
  r.onerror = (e) => h.onError?.(e.error);
  r.onend = finish;
  try { r.start(); } catch { queueMicrotask(() => { h.onError?.('audio-capture'); finish(); }); }
  return { stop() { done = true; h.onEnd = null; try { r.abort(); } catch { /* already stopped */ } } };
}
