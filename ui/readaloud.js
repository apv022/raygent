// Reading a reply aloud with the host's voice, outside any call.
import { speakable } from '/lib.js';
import { ReadAloud } from '/read-aloud.js';
import { fail, state } from '/state.js';
import { renderTimeline, turns } from '/timeline.js';
import { dictating, speechStatus, voice, voiceFetch, voiceParts } from '/voice.js';

// ---------- reading a reply aloud ----------
// The speaker button under a reply reads it with the host's selected voice, outside any call.
export const reader = new ReadAloud((text, signal, status) => voiceFetch('speak', {
  method: 'POST', body: JSON.stringify({ text, ...status.selection }), headers: { 'Content-Type': 'application/json', 'X-Raygent-Voice-Binding': status.binding }, signal,
}), voiceParts, speechStatus);
reader.onchange = () => renderTimeline();
// readKey names a reply by its session and turn, so switching chats never shows the wrong one playing.
export function readKey(i) { return `${state.cur || ''}#${i}`; }
export async function readReply(i) {
  const key = readKey(i);
  if (reader.key === key) { reader.stop(); return; }
  if (voice.on || dictating.active) return;
  const ts = turns(state.tl.items);
  const t = ts[i];
  const text = t ? speakable(t.parts.filter((p) => p.kind === 'assistant').map((p) => p.text).join('\n\n'), 6000) : '';
  if (!text) return;
  try { await reader.play(key, text); }
  catch (err) { if (err?.name !== 'AbortError') fail(new Error('Could not read the reply aloud: ' + err.message)); }
}
