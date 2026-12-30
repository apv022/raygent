import { toast } from '/kit/kit.js';
// One open chat: following its events, the draft, the header.
import { syncPlace } from '/access.js';
import { closeCanvas, loadArts } from '/canvas.js';
import { coderProposal, linkedCoder, openCoderDialog, reviewCoder } from '/coder.js';
import { autosize } from '/composer.js';
import { renderContext } from '/context.js';
import { renderFiles } from '/files.js';
import { patch } from '/dom.js';
import { Timeline, modeOf } from '/lib.js';
import { followLibrary, renderLibNote } from '/library.js';
import { $menu, hideMenu } from '/menus.js';
import { $mm } from '/models.js';
import { closePage, page, showPage } from '/pages.js';
import { flushQueue, renderPlan, renderQueue } from '/plan.js';
import { closePop } from '/pop.js';
import { sawProcess } from '/processes.js';
import { loadSettings, settingsBack } from '/settings.js';
import { closeDrawer, renderSessions, seeSchedule, startNew } from '/sidebar.js';
import { html, render } from '/sol.js';
import { $, $app, $cancel, $text, $who, enc, info, libOnly, startingCoders, state } from '/state.js';
import { renderTimeline } from '/timeline.js';
import { dictating, endCall, phoneCall, voice, voiceSaw } from '/voice.js';
import { loadWorkspace, wsSoon } from '/workspace.js';

// ---------- one chat ----------

// Drafts stay with their chat: switching chats, opening the canvas or a reload keeps what you
// typed (text in sessionStorage, attached files for as long as the page is open).
const drafts = new Map();
export const composerKey = () => state.cur || (state.assistantPrompt ? ':assistant' : '');
const draftKey = (id) => 'raygent.draft.' + (id || '');
export function keepDraft() {
  const k = composerKey();
  drafts.set(k, { files: state.files });
  try { if ($text.value) sessionStorage.setItem(draftKey(k), $text.value); else sessionStorage.removeItem(draftKey(k)); } catch {}
}

export function restoreDraft(id) {
  let t = '';
  try { t = sessionStorage.getItem(draftKey(id)) || ''; } catch {}
  $text.value = t;
  state.files = drafts.get(id || '')?.files || [];
  renderFiles();
  autosize();
}

export function clearDraft() {
  state.files = [];
  renderFiles();
  drafts.delete(composerKey());
  try { sessionStorage.removeItem(draftKey(composerKey())); } catch {}
}

export function open(id) {
  showPage('chat');
  if (id !== state.cur) {
    dictating.discard();
    if (voice.on && id !== voice.session) endCall();
    closeCanvas(); keepDraft(); state.assistantPrompt = false; restoreDraft(id);
  }
  state.cur = id;
  state.draftPlace = null; // the choice was for the chat that was about to start
  history.replaceState(null, '', id ? '#' + enc(id) : location.pathname);
  renderSessions();
  follow(id);
  $text.focus({ preventScroll: true });
}

$('new').addEventListener('click', () => { startNew('chat'); $text.focus(); });
$('new-coder').addEventListener('click', () => openCoderDialog({}));
// Android's Back button asks the page first (the APK calls this). Transient things close
// first: a dialog, a menu, the history drawer, the canvas, settings; then a chat goes back to
// a new one; only then does Back leave the app.
globalThis.raygentBack = () => {
  if (dictating.active) { dictating.discard(); return true; }
  const dlg = document.querySelector('sol-dialog > dialog[open]');
  if (dlg) { dlg.closest('sol-dialog').close(); return true; }
  if (closePop()) return true;
  if (!$menu.hidden) { hideMenu(true); return true; }
  if (!$mm.hidden) { $mm.hidden = true; return true; }
  if (closeDrawer()) return true;
  if (state.canvas) { closeCanvas(); return true; }
  if (page() === 'settings') { settingsBack(); return true; }
  if (closePage()) return true;
  if (state.assistantPrompt || state.cur || state.mode !== 'chat') { startNew('chat'); return true; }
  return false;
};

function stopFollow() {
  state.gen++;
  clearTimeout(state.retry);
  if (state.es) state.es.close();
  state.es = null;
}

// follow replays a chat's events from the start, then follows; a dropped connection
// reconnects from the last Seq applied, so nothing is shown twice or missed.
export function follow(id) {
  stopFollow();
  state.tl = new Timeline();
  state.open = new Set();
  state.online = true;
  state.arts = [];
  state.ws = null;
  state.libChat = null;
  state.planOpen = false;
  renderLibNote();
  renderAll(true);
  if (id && !state.sessions.some((s) => s.id === id) && libOnly().some((s) => s.id === id)) { followLibrary(id); return; }
  if (!id) { if (curMode() === 'coder') loadWorkspace(null); return; }
  const gen = state.gen;
  loadArts(id);
  if (curMode() === 'coder') { loadWorkspace(id); if (!state.settings) loadSettings(false); }
  let wait = 500, epoch = '';
  const connect = () => {
    if (gen !== state.gen) return;
    const es = new EventSource(`/api/sessions/${enc(id)}/events?after=${state.tl.lastSeq}&epochs=1&epoch=${enc(epoch)}`);
    state.es = es;
    es.addEventListener?.('epoch', (m) => {
      if (gen !== state.gen || es !== state.es) return;
      if (epoch && epoch !== m.data) {
        // Reconstructed event sequences use a new numbering space. Historical
        // speech must never be replayed into a call after the runner restarts.
        if (voice.on && voice.session === id) endCall();
        state.tl = new Timeline();
        state.open = new Set();
        renderAll(true);
      }
      epoch = m.data;
    });
    es.onopen = () => { wait = 500; if (!state.online) { state.online = true; renderHead(); } };
    es.onmessage = (m) => {
      if (gen !== state.gen) return;
      let ev;
      try { ev = JSON.parse(m.data); } catch { return; }
      if (state.tl.apply(ev)) {
        if (ev.type === 'schedule_notice') { state.deliveredSchedule = {id, notice:ev.request_id}; seeSchedule(); }
        if (ev.type === 'process') sawProcess(id, ev.process);
        if (ev.type === 'artifact') loadArts(id);
        if ((ev.type === 'done' || ev.type === 'error' || (ev.type === 'tool_result' && state.canvas?.changes)) && curMode() === 'coder') wsSoon(id);
        voiceSaw(id, ev);
        schedule();
      }
    };
    es.onerror = () => {
      es.close();
      if (gen !== state.gen) return;
      if (state.online) { state.online = false; renderHead(); }
      state.retry = setTimeout(connect, wait);
      wait = Math.min(wait * 2, 8000);
    };
  };
  connect();
}

export let frame = 0;
function schedule() {
  if (frame) return;
  frame = requestAnimationFrame(() => { frame = 0; renderAll(false); flushQueue(); });
}

export function renderAll(forceBottom) {
  renderHead();
  renderTimeline(forceBottom);
}

export function current() {
  const i = info();
  const live = state.tl.lastSeq > 0;
  return {
    title: state.tl.title || i?.title || (state.cur ? 'Chat' : 'New chat'),
    state: live ? state.tl.state : (i?.state || 'idle'),
  };
}

// curMode is the open session's workspace, or the one a new session will start in.
export function curMode() { const i = info(); return state.cur && i ? modeOf(i) : state.mode; }
// The strip under the context bar: a Coder task this chat started, or one it proposes.
function renderCoderBar(mode) {
  const bar = $('coder-bar');
  const child = mode === 'chat' ? linkedCoder(state.cur) : null;
  const starting = !child && startingCoders.has(state.cur);
  const proposal = mode === 'chat' && state.cur && !child && !starting && !state.libChat ? coderProposal() : null;
  bar.hidden = !child && !proposal && !starting;
  if (bar.hidden) return;
  const status = child && (child.coder_status === 'confirming' ? 'Waiting for approval' : child.coder_status || child.state);
  render(bar, starting ? html`<span class="spin" aria-hidden="true"></span><span class="cb-item" role="status">Preparing Coder on this runner…</span>`
    : child ? html`<sol-icon name="folder"></sol-icon><span class="cb-item" role="status">Coder · ${status} · ${child.title}</span><button type="button" class="mini" data-open-child>Open Coder</button>`
    : html`<sol-icon name="folder"></sol-icon><span class="cb-item">Coder draft · ${proposal.name}</span><button type="button" class="mini mini-go" data-review-coder>Review task</button>`);
  const open_ = bar.querySelector('[data-open-child]'), review = bar.querySelector('[data-review-coder]');
  if (open_) open_.onclick = () => open(child.id);
  if (review) review.onclick = () => reviewCoder(state.cur);
}

export function renderHead() {
  const c = current();
  const running = !!state.cur && (c.state === 'running' || c.state === 'confirming');
  const typed = !!($text.value.trim() || state.files.length);
  $cancel.hidden = !running;
  $('send').hidden = running && !typed;
  $('queue-send').hidden = !(running && typed) || !!state.libChat;
  $('compose').dataset.typed = String(typed);
  $app.dataset.state = state.cur ? c.state : 'new';
  const mode = curMode();
  if ($app.dataset.mode !== mode) $app.dataset.mode = mode;
  patch($who, state.libChat ? html`<button type="button" class="who-btn" data-menu-cur aria-haspopup="menu" aria-label="${c.title}: more"><span class="who-title">${c.title}</span><sol-icon name="more"></sol-icon></button><span class="tag">Library</span>`
    : state.cur
    ? html`<button type="button" class="who-btn" data-menu-cur aria-haspopup="menu" aria-label="${c.title}: more"><span class="who-title">${c.title}</span><sol-icon name="more"></sol-icon></button>
      ${state.online ? '' : html`<span class="offline">Reconnecting…</span>`}`
    : mode === 'coder' ? html`<span class="who-title">New coding task</span>` : html`<span class="who-title who-quiet">New chat</span>`);
  $text.placeholder = !state.cur ? (mode === 'chat' ? 'Ask anything' : 'Describe the work') : running ? 'Add something' : 'Reply';
  renderCoderBar(mode);
  renderContext(c, mode);
  syncPlace();
  renderPlan();
  renderQueue();
}

// Notification intents navigate only. They never answer an approval.
globalThis.raygentFocusPrompt = (draft, note) => {
  // Never interrupt a live call, an approval dialog or an in-flight submission.
  if (dictating.active || voice.on || phoneCall || state.sending || document.querySelector('dialog[open]')) return false;
  showPage('chat');
  if (!state.assistantPrompt) {
    startNew('chat');
    keepDraft();
    state.assistantPrompt = true;
    restoreDraft(composerKey());
    renderHead();
  }
  if ($text.disabled || !$text.getClientRects().length) return false;
  if (typeof draft === 'string' && draft.trim() && draft.length <= 16384) {
    const cur = $text.value.trim();
    $text.value = cur ? `${cur}\n\n${draft}` : draft;
    $text.dispatchEvent(new Event('input', { bubbles: true }));
    const runner = state.settings?.host_name || state.settings?.host || '';
    const where = runner ? ` It goes to ${runner} only when you press Send.` : '';
    toast(typeof note === 'string' && note.length <= 300 && !runner ? note
      : `Screen text from Android is in your message.${where}`);
  }
  $text.focus({ preventScroll: true });
  return document.activeElement === $text;
};

globalThis.raygentChat = (id) => {
  if (/^[A-Za-z0-9_.-]{1,128}$/.test(id) && id !== '.' && id !== '..') open(id);
};
