// Reading a reply aloud with the host's voice, outside any call.
import { speakable } from '/lib.js';
import { ReadAloud } from '/read-aloud.js';
import { fail, state } from '/state.js';
import { renderTimeline, turns } from '/timeline.js';
import { dictating, voice, voiceFetch, voiceParts } from '/voice.js';

// ---------- reading a reply aloud ----------
// The speaker button under a reply reads it with the host's selected voice, outside any call.
export const reader = new ReadAloud(async (text, signal, binding) => (await voiceFetch('speak', {
  method: 'POST', body: JSON.stringify({ text }), headers: { 'Content-Type': 'application/json', 'X-Raygent-Voice-Binding': binding }, signal,
})).arrayBuffer(), voiceParts, async signal => {
  const status = await (await voiceFetch('status', { signal })).json();
  if (!status.ready || !status.binding) throw new Error(status.error || 'Update Raygent on this device before reading aloud.');
  return status.binding;
});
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
