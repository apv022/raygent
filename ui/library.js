// The shared chat library: chats in the owner's Drive, whichever device ran them.
import { follow, open, renderAll, renderHead } from '/chat.js';
import { libraryTimeline } from '/lib.js';
import { renderSessions } from '/sidebar.js';
import { call } from '/sol.js';
import { $, fail, libOnly, removedLib, state } from '/state.js';

// ---------- the shared chat library ----------
// Chats live in SolDrive/Raygent/Chats whichever device runs them. This device reads them
// through the app (Files actions and blobs on a phone), keeps the last copy for offline, and
// lists the ones the selected runner doesn't have. Reading never runs or resumes anything.

let libKey = '', libBusy = false;
export function libraryTick(key) { if (key !== libKey) { libKey = key; loadLibrary(); } }
export async function loadLibrary() {
  if (libBusy) return;
  libBusy = true;
  const before = state.lib;
  try {
    const r = await call('raygent.library', {});
    state.lib = { chats: (r.chats || []).filter((c) => !removedLib.has(c.chat)), stale: !!r.stale, error: r.error || '', loaded: true };
  } catch (e) {
    // No library here (not_implemented) or the Drive can't be read: keep what we have.
    if (state.lib.chats.length) state.lib = { ...state.lib, stale: true, error: e?.message || '' };
  } finally { libBusy = false; }
  if (state.libChat && state.lib.loaded && !state.lib.stale && !state.sessions.some(s => s.id === state.cur)
      && before.chats.some(c => c.chat === state.cur) && !state.lib.chats.some(c => c.chat === state.cur)) {
    open(null);
    return;
  }
  if (JSON.stringify(state.lib) === JSON.stringify(before)) return;
  renderSessions();
  renderHead();
  if (state.cur && !state.libChat && state.sessionsLoaded && !state.sessions.some((s) => s.id === state.cur) && libOnly().some((s) => s.id === state.cur)) follow(state.cur);
}

export async function followLibrary(id) {
  const gen = state.gen;
  const meta = libOnly().find((s) => s.id === id);
  state.libChat = { id, title: meta?.title || 'Chat', messages: [], stale: false, error: '' };
  renderLibNote();
  try {
    const r = await call('raygent.library_chat', { chat: id });
    if (gen !== state.gen) return;
    state.libChat = { id, title: r.chat?.title || state.libChat.title, messages: r.messages || [], stale: !!r.stale, error: r.error || '' };
    state.tl = libraryTimeline(state.libChat.messages);
    state.tl.title = state.libChat.title;
  } catch (e) {
    if (gen !== state.gen) return;
    state.libChat.error = e?.message || 'Could not read this chat';
    fail(e);
  }
  renderLibNote();
  renderAll(true);
}

export function renderLibNote() {
  const n = $('lib-note'), c = state.libChat;
  n.hidden = !c;
  if (!c) return;
  n.textContent = `This chat is in your library, not on the device that runs your tasks. Sending starts a new chat there that includes this conversation.${c.stale ? ' Showing the last copy read: the Drive can\'t be reached now.' : ''}${c.error && !c.stale ? ' ' + c.error : ''}`;
}
