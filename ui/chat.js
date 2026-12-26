// One open chat: following its events, the draft, the header.
import { closeCanvas, loadArts } from '/canvas.js';
import { coderProposal, linkedCoder, openCoderDialog, reviewCoder } from '/coder.js';
import { autosize } from '/composer.js';
import { renderFiles } from '/files.js';
import { Timeline, modeOf, runnerLabel, turnLabel, turnModel } from '/lib.js';
import { followLibrary, renderLibNote } from '/library.js';
import { $menu, hideMenu } from '/menus.js';
import { $mm } from '/models.js';
import { closeSettings, loadSettings } from '/settings.js';
import { closeDrawer, renderSessions, seeSchedule, startNew } from '/sidebar.js';
import { html, render } from '/sol.js';
import { $, $app, $cancel, $text, $who, enc, info, libOnly, startingCoders, state } from '/state.js';
import { renderTimeline } from '/timeline.js';
import { dictating, endCall, phoneCall, voice, voiceSaw } from '/voice.js';
import { branchChip, loadWorkspace, wsSoon } from '/workspace.js';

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
  if (!$('settings').hidden) { $('settings').hidden = true; $('chat').hidden = false; }
  if (id !== state.cur) {
    dictating.discard();
    if (voice.on && id !== voice.session) endCall();
    closeCanvas(); keepDraft(); state.assistantPrompt = false; restoreDraft(id);
  }
  state.cur = id;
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
  if (!$menu.hidden) { hideMenu(true); return true; }
  if (!$mm.hidden) { $mm.hidden = true; return true; }
  if (closeDrawer()) return true;
  if (state.canvas) { closeCanvas(); return true; }
  if (!$('settings').hidden) { closeSettings(); return true; }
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
  frame = requestAnimationFrame(() => { frame = 0; renderAll(false); });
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
const RUN_LABEL = { cancelled: 'Cancelled', interrupted: 'Interrupted', completed: 'Completed', running: 'Working', confirming: 'Waiting for you', idle: 'Ready', failed: 'Last task failed' };
// The Coder strip: one quiet line that says where work happens and what the agent may do,
// before and during a task: device, folder, branch and changes, permission, run state. A
// waiting approval shows here too, so it is never out of sight.
function renderCoderBar(c, mode) {
  const bar = $('coder-bar');
  if (mode !== 'coder') {
    const child = linkedCoder(state.cur);
    if (!child && startingCoders.has(state.cur)) {
      bar.hidden = false;
      render(bar, html`<span role="status">Preparing Coder on this runner…</span>`);
      return;
    }
    const proposal = state.cur && !child && !state.libChat && coderProposal();
    bar.hidden = !child && !proposal;
    if (proposal) {
      render(bar, html`<span class="cb-item">Coder draft · ${proposal.name}</span>
        <button type="button" class="mini" data-review-coder>Review task</button>`);
      bar.querySelector('[data-review-coder]').onclick = () => reviewCoder(state.cur);
    }
    if (child) {
      const status = child.coder_status === 'confirming' ? 'Waiting for approval' : child.coder_status;
      render(bar, html`<span class="cb-item" role="status">Coder · ${status} · ${child.title}</span>
        <button type="button" class="mini" data-open-child>Open Coder</button>`);
      bar.querySelector('[data-open-child]').onclick = () => open(child.id);
    }
    return;
  }
  const s = state.status || {}, st = state.settings;
  const i = info();
  const device = i?.owner || (st?.host ? st.host_name || 'another device' : s.node || 'this device');
  const folder = state.cur ? i?.project : state.coderProject?.path;
  const network = i?.project_network === 'pasta' ? 'Internet enabled' : i?.project_network === 'none' ? 'Offline' : state.cur ? 'Network unverified · new task for defaults' : 'Network set at start';
  const perm = folder ? 'Dedicated container · /work · ' + network : 'Project required · start a new Coder task';
  bar.hidden = false;
  render(bar, html`<span class="cb-item" title="Runs on"><sol-icon name="device"></sol-icon>${device}</span>
    ${folder ? html`<span class="cb-item cb-dir" title="Starting folder"><sol-icon name="folder"></sol-icon><code>${folder}</code></span>` : 'Folder unverified'}
    ${branchChip()}
    ${perm ? html`<span class="cb-item cb-access" title="Only the chosen project is mounted"><sol-icon name="folder"></sol-icon>${perm}</span>` : ''}
    ${state.cur ? html`<span class="cb-item cb-state st-${c.state}" role="status">${RUN_LABEL[i?.coder_status || c.state] || c.state}</span>` : html`<span class="cb-item cb-state">Nothing runs until you send</span>`}`);
}
export function renderHead() {
  const c = current();
  const running = !!state.cur && (c.state === 'running' || c.state === 'confirming');
  $cancel.hidden = !running;
  $('send').hidden = running && !$text.value.trim();
  $app.dataset.state = state.cur ? c.state : 'new';
  const mode = curMode();
  if ($app.dataset.mode !== mode) $app.dataset.mode = mode;
  const task = mode === 'coder' && !state.libChat ? state.cur || '' : '';
  if ($app.dataset.accessTask !== task) $app.dataset.accessTask = task;
  render($who, state.libChat ? html`<button type="button" class="who-btn" data-menu-cur aria-haspopup="menu" aria-label="${c.title}: more"><span class="who-title">${c.title}</span><sol-icon name="more"></sol-icon></button><span class="tag">Library</span>`
    : state.cur
    ? html`<button type="button" class="who-btn" data-menu-cur aria-haspopup="menu" aria-label="${c.title}: more"><span class="who-title">${c.title}</span><sol-icon name="more"></sol-icon></button>
      ${mode === 'coder' ? html`<span class="tag mode-coder">Coder</span>` : ''}${state.online ? '' : html`<span class="offline">Reconnecting…</span>`}`
    : mode === 'coder' ? html`<span class="who-title">New coding task</span><span class="tag mode-coder">Coder</span>` : html`<span class="who-title who-quiet">Raygent</span>`);
  $text.placeholder = !state.cur ? (mode === 'chat' ? 'Ask anything' : 'Describe the project work') : running ? 'Add to the task; it reads this at its next step' : mode === 'coder' ? 'Reply to the task…' : 'Reply to Raygent…';
  renderCoderBar(c, mode);
  const s = state.status;
  const owner = state.cur && (info()?.owner || state.settings?.host_name);
  const nextModel = state.online && !running && info()?.model_override;
  const label = nextModel ? [nextModel, owner].filter(Boolean).join(' · ') : (owner ? turnLabel(state.tl.items, owner, state.online, running)
    : s?.remote || s?.model_configured ? s.model : 'Set up a model');
  const runner = $('runner-chip');
  const st = state.settings;
  runner.hidden = (!st && !s) || curMode() === 'coder';
  runner.textContent = st?.host_name || (s?.remote && s.node !== 'none' ? s.node : '') || (st?.client_only || s?.remote ? 'Select runner' : 'Local');
  const picked = st?.devices?.find(device => device.id === st?.host);
  const readiness = picked?.state === 'ready' ? 'Ready'
    : st?.host ? (picked ? runnerLabel(picked) : 'Unavailable')
    : st?.client_only ? 'Choose a paired runner' : '';
  if (st?.host && (!picked || picked.state !== 'ready')) runner.textContent += ' · Not ready';
  runner.title = 'Run tasks on ' + runner.textContent + (st?.host_auto ? ' (automatic)' : '') +
    (readiness ? '. ' + readiness : '');
  runner.setAttribute('aria-label', runner.title);
  const chip = $('model-chip');
  chip.textContent = label;
  const used = owner && state.online ? turnModel(state.tl.items) : null;
  const provenance = nextModel ? 'Next model: ' : used?.previous ? 'Last known model: ' : used?.requested ? 'Requested model: ' : 'Model: ';
  chip.title = provenance + label;
  chip.setAttribute('aria-label', provenance + label);
}
// Notification intents navigate only. They never answer an approval.
globalThis.raygentFocusPrompt = () => {
  // Never interrupt a live call, an approval dialog or an in-flight submission.
  if (dictating.active || voice.on || phoneCall || state.sending || document.querySelector('dialog[open]')) return false;
  closeSettings();
  if (!state.assistantPrompt) {
    startNew('chat');
    keepDraft();
    state.assistantPrompt = true;
    restoreDraft(composerKey());
    renderHead();
  }
  if ($text.disabled || !$text.getClientRects().length) return false;
  $text.focus({ preventScroll: true });
  return document.activeElement === $text;
};
globalThis.raygentChat = (id) => {
  if (/^[A-Za-z0-9_.-]{1,128}$/.test(id) && id !== '.' && id !== '..') open(id);
};
