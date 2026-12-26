// Raygent UI. Everything it does is an action (sol.call) or a read-only event stream the app
// serves for the UI (/api/sessions/...). Every value that came from data reaches the DOM through
// html`` (escaped); model text goes through markdown(), which escapes before it formats.
import { call, html, raw, render } from '/sol.js';
import { toast } from '/kit/kit.js';
import {
  Timeline, markdown, listTime, clock, fmtMillis, usageLine, prettyArgs, callSummary,
  answerLabel, sendsOnKey, modeOf, artifactFileName, speakable, speechParts, agentName, agentIcon, spokenPrompt, unspoken, runnerLabel, turnLabel, turnModel, clampPane, artifactSegments,
  diffLines, changeGroups, taskChangeCount, statusWord, handoff, fileBlock, splitAttachments, fileSize, patchOf,
  Catalogs, pickerOptions, normBase, libraryTimeline, libraryPrompt, webLinks, publicLink,
} from '/lib.js';
import { dictation } from '/dictation.js';
import { LiveCall } from '/live.js';
import { CallAudio } from '/voice-audio.js';
import { ReadAloud } from '/read-aloud.js';
import { planningPanel } from '/planning.js';
import { projectDraft } from '/access.js'; // Chat access: runner, /work mount and access level (docs/CHAT-ACCESS.md)

const $ = (id) => document.getElementById(id);
const $app = $('app'), $sessions = $('sessions'), $timeline = $('timeline'), $scroll = $('scroll');
const $who = $('who'), $text = $('text'), $cancel = $('cancel'), $notes = $('notes');

// ---------- reading a reply aloud ----------
// The speaker button under a reply reads it with the host's selected voice, outside any call.
const reader = new ReadAloud(async (text, signal, binding) => (await voiceFetch('speak', {
  method: 'POST', body: JSON.stringify({ text }), headers: { 'Content-Type': 'application/json', 'X-Raygent-Voice-Binding': binding }, signal,
})).arrayBuffer(), voiceParts, async signal => {
  const status = await (await voiceFetch('status', { signal })).json();
  if (!status.ready || !status.binding) throw new Error(status.error || 'Update Raygent on this device before reading aloud.');
  return status.binding;
});
reader.onchange = () => renderTimeline();

const startingCoders = new Set();
const state = {
  sessions: [],
  sessionsErr: null,
  sessionsLoaded: false,
  lib: { chats: [], stale: false, error: '', loaded: false }, // the shared chat library (Drive), read whatever runner is selected
  libChat: null, // the open chat when it is only in the library: { id, title, messages, stale, error }
  cur: decodeURIComponent(location.hash.slice(1)) || null, // session id; null = a new chat
  tl: new Timeline(),
  gen: 0,
  es: null,
  retry: 0,
  online: true,
  open: new Set(), // keys of expanded details
  busy: new Set(), // confirmation ids being answered
  status: null,
  learned: null,
  settings: null,
  ruleSel: '',
  explainCall: '',
  explainOut: '',
  sending: false,
  q: '',
  renaming: null,
  showArchived: false, // the list shows archived chats instead of the others
  // Chat uses available runner tools. Coder requires an explicit mode change.
  mode: 'chat',
  grantInfo: null, // raygent.grants: each grant and whether it works on this node
  tabs: [], // open artifact tabs of the canvas: { id, rev, title, kind, source }
  canvas: null, // { id, rev, meta, content, source } for an artifact, { changes: true, path, diff } for changes
  arts: [], // this session's artifacts
  ws: null, // the Coder working folder: raygent.workspace for the open session, or { error }
};

const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
const enc = encodeURIComponent;
const removedLib = new Set(); // A completed delete wins over a library response already in flight.
// Chats that are in the shared library but not on the selected runner (a runner that is offline,
// another device's chat). A chat the runner has is shown from the runner, never twice.
function libOnly() {
  const have = new Set(state.sessions.map((s) => s.id));
  return state.lib.chats.filter((c) => !have.has(c.chat) && !removedLib.has(c.chat)).map((c) => ({
    id: c.chat, title: c.title, updated: c.updated, archived: !!c.archived, owner: c.device, mode: c.mode, state: 'idle', library: true,
  }));
}
const allSessions = () => state.sessions.concat(libOnly()).sort((a, b) => Date.parse(b.updated || 0) - Date.parse(a.updated || 0));
const info = () => allSessions().find((s) => s.id === state.cur) || null;
const isOpen = (k) => (state.open.has(k) ? raw('open') : '');

// ---------- chats ----------

function renderSessions() {
  const q = state.q.trim().toLowerCase();
  const every = allSessions();
  const nArchived = every.filter((s) => s.archived).length;
  if (!nArchived) state.showArchived = false;
  const shown = every.filter((s) => !!s.archived === state.showArchived);
  const list = q ? shown.filter((s) => (s.title || '').toLowerCase().includes(q)) : shown;
  const toggle = nArchived ? html`<button type="button" class="side-archived" data-show-archived>
      <sol-icon name="${state.showArchived ? 'back' : 'folder'}"></sol-icon>${state.showArchived ? 'Back to recent' : `Archived (${nArchived})`}</button>` : '';
  $('recent-label').textContent = state.showArchived ? 'Archived' : 'Recent';
  const err = state.sessionsErr;
  const note = err ? html`<div class="side-error" role="alert" data-kind="${err.kind}"><strong>${err.kind === 'denied' ? 'Not allowed' : 'Device unavailable'}</strong>
      <p>${err.message} Showing your chat library.</p></div>`
    : state.lib.stale ? html`<p class="side-empty" role="status">Showing the last copy of your library${state.lib.error ? ': ' + state.lib.error : ''}.</p>` : '';
  if (err && !list.length) {
    const fix = err.kind === 'denied' && globalThis.RaygentAndroid
      ? html`<button type="button" class="mini" data-sol-reconnect>Reconnect to Sol</button>` : '';
    render($sessions, html`<div class="side-error" role="alert" data-kind="${err.kind}"><strong>${err.kind === 'denied' ? 'Not allowed' : 'Device unavailable'}</strong>
      <p>${err.message}</p>${fix}</div>`);
  } else if (!list.length) {
    render($sessions, html`<p class="side-empty">${q ? 'Nothing matches.' : 'Your chats and coding tasks show up here.'}</p>${toggle}`);
  } else {
    render($sessions, html`${list.length && err ? note : state.lib.stale ? note : ''}${list.map((s) => html`
      <div class="sess st-${s.state}" role="listitem" aria-current="${s.id === state.cur ? 'page' : 'false'}">
        ${state.renaming === s.id
          ? html`<input class="rename" data-rename="${s.id}" value="${s.title || ''}" aria-label="Title">`
          : html`<button type="button" class="sess-open" data-id="${s.id}" title="${listTime(s.updated)}${s.owner ? ' · ' + s.owner : ''}${s.library ? ' · in your library' : ''}"><span class="sess-title">${s.title || 'Untitled'}</span>
            ${s.schedule_notice && localStorage.getItem('raygent.seen.'+s.id)!==s.schedule_notice ? html`<span class="sess-mode">Unread</span>` : ''}
            ${modeOf(s) === 'coder' ? html`<span class="sess-mode">Coder</span>` : ''}
            ${s.library ? html`<span class="sess-mode" title="Read from your chat library">Library</span>` : ''}
            ${s.state === 'running' || s.state === 'confirming' ? html`<span class="sess-dot" aria-label="${s.state === 'running' ? 'Working' : 'Waiting for you'}"></span>` : ''}</button>
            <button type="button" class="sess-more" data-menu="${s.id}" aria-label="More for ${s.title || 'this chat'}"><sol-icon name="more"></sol-icon></button>`}
      </div>`)}${toggle}`);
    const r = $sessions.querySelector('[data-rename]');
    if (r) { r.focus(); r.select(); }
  }
  const waiting = state.sessions.filter((s) => s.state === 'confirming').length;
  document.title = waiting ? `(${waiting}) Raygent` : 'Raygent';
}

// startNew opens an empty session in mode: Chat for New chat, Coder only from the handoff.
function startNew(mode = 'chat') {
  dictating.discard();
  if (assistantPrompt) {
    keepDraft();
    assistantPrompt = false;
    restoreDraft(null);
  }
  if (voice.on) endCall();
  state.mode = mode;
  state.coderProject = null;
  if (state.cur) open(null);
  else { closeCanvas(); renderAll(true); renderSessions(); }
  if (mode === 'coder') { if (!state.settings) loadSettings(false); loadWorkspace(null); }
  closeDrawer(false);
}

$sessions.addEventListener('click', (e) => {
  if (e.target.closest('[data-sol-reconnect]')) { RaygentAndroid.connectSol(); return; }
  if (e.target.closest('[data-show-archived]')) { state.showArchived = !state.showArchived; renderSessions(); return; }
  const m = e.target.closest('[data-menu]');
  if (m) { e.stopPropagation(); showMenu(m, m.dataset.menu); return; }
  const b = e.target.closest('[data-id]');
  if (b) { open(b.dataset.id); closeDrawer(false); }
});

// ---------- menus: a chat's ⋯, the composer's +, artifacts ----------
// One popup menu at a time. Items are { act, icon, label, danger, disabled }; a choice runs
// menuAct(act, ctx). Arrow keys move, Escape closes and gives focus back to the opener.

const $menu = $('menu');
let menuFor = null, menuCtx = null, menuAnchor = null;
function popMenu(anchor, items, ctx = null, { above = false } = {}) {
  menuCtx = ctx;
  menuFor = ctx?.session || null;
  menuAnchor = anchor;
  render($menu, html`${items.map((it) => html`<button type="button" role="menuitem" data-act="${it.act}" data-arg="${it.arg ?? ''}"
    class="${it.danger ? 'danger-item' : ''}" ${it.disabled ? raw('disabled') : ''}><sol-icon name="${it.icon}"></sol-icon><span>${it.label}</span></button>`)}`);
  const r = anchor.getBoundingClientRect();
  $menu.hidden = false;
  anchor.setAttribute('aria-expanded', 'true');
  const mw = $menu.offsetWidth, mh = $menu.offsetHeight;
  $menu.style.left = Math.max(8, Math.min(r.left, innerWidth - mw - 8)) + 'px';
  const top = above || r.bottom + mh + 8 > innerHeight ? r.top - mh - 4 : r.bottom + 4;
  $menu.style.top = Math.max(8, top) + 'px';
  $menu.querySelector('button:not([disabled])')?.focus({ preventScroll: true });
}
function hideMenu(refocus = false) {
  if ($menu.hidden) return;
  $menu.hidden = true;
  menuAnchor?.setAttribute('aria-expanded', 'false');
  if (refocus && menuAnchor?.isConnected) menuAnchor.focus({ preventScroll: true });
  menuFor = null;
}
document.addEventListener('click', (e) => { if (!$menu.hidden && !e.target.closest('#menu')) hideMenu(); }, true);
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !$menu.hidden) { e.preventDefault(); e.stopImmediatePropagation(); hideMenu(true); } }, true);
$menu.addEventListener('keydown', (e) => {
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
  e.preventDefault();
  const items = [...$menu.querySelectorAll('button:not([disabled])')];
  const i = items.indexOf(document.activeElement);
  items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length]?.focus();
});
$menu.addEventListener('click', (e) => {
  const b = e.target.closest('[data-act]');
  if (!b) return;
  const ctx = menuCtx;
  hideMenu();
  menuAct(b.dataset.act, ctx, b.dataset.arg);
});

// The ⋯ menu of a chat or a coding task: everything about this conversation.
function showMenu(anchor, id) {
  const s = allSessions().find((x) => x.id === id);
  if (!s) return;
  if (s.library) {
    popMenu(anchor, [{ act: 'delete', icon: 'trash', label: 'Delete library copy', danger: true }], { session: id });
    return;
  }
  const archived = !!s?.archived, coder = s ? modeOf(s) === 'coder' : false, here = id === state.cur;
  const running = here && ['running', 'confirming'].includes(current().state);
  const items = [{ act: 'rename', icon: 'edit', label: 'Rename' }];
  if (here && state.arts.length) items.push({ act: 'artifacts', icon: 'grid', label: state.arts.length === 1 ? '1 artifact…' : `${state.arts.length} artifacts…` });
  if (here && coder) items.push({ act: 'changes', icon: 'tag', label: 'Review changes' });
  if (here && !coder && !archived && !startingCoders.has(id) && !linkedCoder(id)) items.push({act:'dispatch', icon:'device', label:'Run Coder in background…'});
  if (here && !coder) items.push({ act: 'continue-coder', icon: 'device', label: 'Continue in Coder…' });
  if (here && !coder && !archived && !running && state.tl.lastSeq > 0) items.push({ act: 'skill', icon: 'bolt', label: 'Make a skill' });
  items.push({ act: archived ? 'unarchive' : 'archive', icon: 'folder', label: archived ? 'Move back to recent' : 'Archive' });
  items.push({ act: 'delete', icon: 'trash', label: 'Delete', danger: true });
  popMenu(anchor, items, { session: id });
}

function menuAct(act, ctx, arg) {
  const id = ctx?.session;
  switch (act) {
    case 'rename': state.renaming = id; openDrawer(); setSide('open'); renderSessions(); break;
    case 'delete': askDelete(id); break;
    case 'archive': case 'unarchive': archive(id, act === 'archive'); break;
    case 'artifacts': showArtsMenu(menuAnchor || $who); break;
    case 'art': openCanvas(arg); break;
    case 'changes': openChanges(); break;
    case 'dispatch': reviewCoder(id); break;
    case 'continue-coder': openCoderDialog({ from: id }); break;
    case 'skill': makeSkill(); break;
    case 'drive': openDrive(); break;
    case 'attach': $('file-in').click(); break;
    case 'use-art': showArtsMenu($('plus'), { attach: true }); break;
    case 'attach-art': attachArtifact(arg); break;
    case 'new-coder': openCoderDialog({}); break;
  }
}

async function archive(id, on) {
  try {
    await call('raygent.archive', { session: id, archived: on });
    const s = state.sessions.find((x) => x.id === id);
    if (s) s.archived = on;
    renderSessions();
    toast(on ? 'Archived. It stays readable under Archived at the end of the list.' : 'Moved back to the list.');
  } catch (err) { fail(err); }
}

async function saveRename(input) {
  const id = input.dataset.rename, title = input.value.trim();
  state.renaming = null;
  const s = state.sessions.find((x) => x.id === id);
  if (title && s && title !== s.title) {
    s.title = title;
    if (id === state.cur) state.tl.title = title;
    try { await call('raygent.rename', { session: id, title }); } catch (err) { fail(err); }
  }
  renderSessions();
  renderHead();
}
$sessions.addEventListener('keydown', (e) => {
  const r = e.target.closest('[data-rename]');
  if (!r) return;
  if (e.key === 'Enter') { e.preventDefault(); saveRename(r); }
  if (e.key === 'Escape') { state.renaming = null; renderSessions(); }
});
$sessions.addEventListener('focusout', (e) => { const r = e.target.closest('[data-rename]'); if (r && state.renaming) saveRename(r); });

let deleting = null;
function askDelete(id) {
  const s = allSessions().find((x) => x.id === id);
  if (!s) return;
  const project = !s.library && !!s.project;
  if (project && !s.stream_epoch) { toast('Refresh this runner’s task history before deleting.'); return; }
  deleting = {id, library: !!s.library, epoch: project ? s.stream_epoch : ''};
  $('del-cleanup-row').hidden = !project;
  $('del-cleanup').checked = false;
  const name = s.title || 'This chat';
  $('del-text').textContent = s.library
    ? `Delete “${name}” from the shared Library on all your devices? This won’t delete a live session or any files saved to Drive.`
     : project ? `Delete history for “${name}” on ${s.owner} and hide its Library copy? ${s.project} and AGENTS.md stay intact. The container stays as it is, even if running.`
    : `“${name}” will be deleted on its runner and hidden in the shared Library after sync. Files saved to Drive stay there.`;
  $('del-dialog').show();
}
$('del-cancel').addEventListener('click', () => { deleting = null; $('del-dialog').close?.(); $('del-dialog').removeAttribute('open'); });
$('del-ok').addEventListener('click', async () => {
  const target = deleting;
  deleting = null;
  $('del-dialog').close?.();
  $('del-dialog').removeAttribute('open');
  if (!target) return;
  const {id, library, epoch} = target;
  const cleanup = !!epoch && $('del-cleanup').checked;
  try {
    if (library) await call('raygent.library_delete', { chat: id });
    else await call('raygent.delete', { session: id, ...(epoch ? {project_epoch:epoch, cleanup} : {}) });
    removedLib.add(id);
    state.lib.chats = state.lib.chats.filter((x) => x.chat !== id);
    if (!library) state.sessions = state.sessions.filter((x) => x.id !== id);
    if (state.cur === id && (!library || !state.sessions.some((x) => x.id === id))) open(null);
    renderSessions();
    renderHead();
    toast(library ? 'Library copy deleted.' : epoch ? (cleanup ? 'History and stopped container deleted. Project kept.' : 'History deleted. Container and project kept.') : 'Chat deleted.');
    loadLibrary();
  } catch (err) { fail(err); }
});

// ---------- history: a sidebar on wide screens, a drawer on phones ----------

const PHONE = matchMedia('(max-width: 760px)');
$app.dataset.side = localStorage.getItem('raygent.side') || 'open';
function setSide(v) { $app.dataset.side = v; localStorage.setItem('raygent.side', v); }
const drawerOpen = () => $app.dataset.drawer === 'open';
function openDrawer() {
  if (!PHONE.matches) { setSide('open'); return; }
  dictating.discard();
  $app.dataset.drawer = 'open';
  $('scrim').hidden = false;
  $('side-open').setAttribute('aria-expanded', 'true');
  $('side').querySelector('#new')?.focus({ preventScroll: true });
}
function closeDrawer(refocus = true) {
  if (!drawerOpen()) return false;
  delete $app.dataset.drawer;
  $('scrim').hidden = true;
  $('side-open').setAttribute('aria-expanded', 'false');
  if (refocus) $('side-open').focus({ preventScroll: true });
  return true;
}
PHONE.addEventListener('change', () => closeDrawer(false));
$('side-close').addEventListener('click', () => { if (!closeDrawer()) setSide('closed'); });
$('side-open').addEventListener('click', () => { if (PHONE.matches) (drawerOpen() ? closeDrawer() : openDrawer()); else setSide($app.dataset.side === 'closed' ? 'open' : 'closed'); });
$('scrim').addEventListener('click', () => closeDrawer());
$('side').addEventListener('keydown', (e) => { if (e.key === 'Escape' && drawerOpen() && $menu.hidden) { e.preventDefault(); closeDrawer(); } });
$('side-new').addEventListener('click', () => { startNew('chat'); $text.focus(); });
$('search').addEventListener('input', (e) => { state.q = e.target.value; renderSessions(); });

// Only acknowledge a delivered update once its conversation is visible.
let deliveredSchedule;
function seeSchedule() {
  if (!deliveredSchedule || deliveredSchedule.id !== state.cur || document.hidden || $('chat').hidden) return;
  localStorage.setItem('raygent.seen.' + state.cur, deliveredSchedule.notice);
  deliveredSchedule = null;
  renderSessions();
}
document.addEventListener('visibilitychange', seeSchedule);

function listStream() {
  const es = new EventSource('/api/sessions/stream');
  es.addEventListener('sessions', (m) => {
    try { state.sessions = JSON.parse(m.data); } catch { return; }
    state.sessionsErr = null;
    state.sessionsLoaded = true;
    libraryTick('ok');
    // The runner has this chat after all (it came online): follow it there, not from the library.
    if (state.libChat && state.sessions.some((s) => s.id === state.cur)) follow(state.cur);
    renderSessions();
    renderHead();
  });
  // The device that runs tasks can't be listed: permission or reachability, never "no chats".
  es.addEventListener('sessions_error', (m) => {
    try { state.sessionsErr = JSON.parse(m.data); } catch { return; }
    state.sessions = [];
    state.sessionsLoaded = true;
    libraryTick(state.sessionsErr?.kind || 'error');
    renderSessions();
    renderHead();
  });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) loadLibrary(); });
  // A Library-only deletion on another device need not change this runner's session list.
  setInterval(() => { if (!document.hidden) loadLibrary(); }, 20000);
}

// ---------- the shared chat library ----------
// Chats live in SolDrive/Raygent/Chats whichever device runs them. This device reads them
// through the app (Files actions and blobs on a phone), keeps the last copy for offline, and
// lists the ones the selected runner doesn't have. Reading never runs or resumes anything.

let libKey = '', libBusy = false;
function libraryTick(key) { if (key !== libKey) { libKey = key; loadLibrary(); } }
async function loadLibrary() {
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

async function followLibrary(id) {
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

function renderLibNote() {
  const n = $('lib-note'), c = state.libChat;
  n.hidden = !c;
  if (!c) return;
  n.textContent = `This chat is in your library, not on the device that runs your tasks. Sending starts a new chat there that includes this conversation.${c.stale ? ' Showing the last copy read: the Drive can\'t be reached now.' : ''}${c.error && !c.stale ? ' ' + c.error : ''}`;
}

// ---------- one chat ----------

// Drafts stay with their chat: switching chats, opening the canvas or a reload keeps what you
// typed (text in sessionStorage, attached files for as long as the page is open).
const drafts = new Map();
let assistantPrompt = false;
const composerKey = () => state.cur || (assistantPrompt ? ':assistant' : '');
const draftKey = (id) => 'raygent.draft.' + (id || '');
function keepDraft() {
  const k = composerKey();
  drafts.set(k, { files: state.files });
  try { if ($text.value) sessionStorage.setItem(draftKey(k), $text.value); else sessionStorage.removeItem(draftKey(k)); } catch {}
}
function restoreDraft(id) {
  let t = '';
  try { t = sessionStorage.getItem(draftKey(id)) || ''; } catch {}
  $text.value = t;
  state.files = drafts.get(id || '')?.files || [];
  renderFiles();
  autosize();
}
function clearDraft() {
  state.files = [];
  renderFiles();
  drafts.delete(composerKey());
  try { sessionStorage.removeItem(draftKey(composerKey())); } catch {}
}

function open(id) {
  if (!$('settings').hidden) { $('settings').hidden = true; $('chat').hidden = false; }
  if (id !== state.cur) {
    dictating.discard();
    if (voice.on && id !== voice.session) endCall();
    closeCanvas(); keepDraft(); assistantPrompt = false; restoreDraft(id);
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
  if (assistantPrompt || state.cur || state.mode !== 'chat') { startNew('chat'); return true; }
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
function follow(id) {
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
        if (ev.type === 'schedule_notice') { deliveredSchedule = {id, notice:ev.request_id}; seeSchedule(); }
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

let frame = 0;
function schedule() {
  if (frame) return;
  frame = requestAnimationFrame(() => { frame = 0; renderAll(false); });
}

function renderAll(forceBottom) {
  renderHead();
  renderTimeline(forceBottom);
}

function current() {
  const i = info();
  const live = state.tl.lastSeq > 0;
  return {
    title: state.tl.title || i?.title || (state.cur ? 'Chat' : 'New chat'),
    state: live ? state.tl.state : (i?.state || 'idle'),
  };
}

// curMode is the open session's workspace, or the one a new session will start in.
function curMode() { const i = info(); return state.cur && i ? modeOf(i) : state.mode; }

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

function renderHead() {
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

// ---------- the conversation ----------

const SUGGESTIONS = {
  chat: [
    'Build a wave simulator I can play with',
    'Explain what pairing a device does in Sol',
    'Compare two approaches in a table',
  ],
  coder: [
    'Run the tests and fix whatever fails',
    'Find every TODO in this repo and list them by file',
    'Explain how this project is laid out',
  ],
};

// turns groups the timeline as a conversation: each prompt, then the reply's pieces, with
// runs of tool calls folded into one activity block and the model calls kept for Details.
function turns(items) {
  const out = [];
  let t = null;
  const newTurn = (user) => { t = { user, parts: [], calls: [], usage: null }; out.push(t); };
  for (const it of items) {
    if (it.kind === 'model') continue;
    if (it.kind === 'user') { newTurn(it); continue; }
    if (!t) newTurn(null);
    if (it.kind === 'call') { t.calls.push(it); continue; }
    if (it.kind === 'usage') { t.usage = it; continue; }
    const last = t.parts[t.parts.length - 1];
    if (it.kind === 'tool' || (it.kind === 'notice' && it.tone === 'warn')) {
      if (last && last.kind === 'activity') last.items.push(it);
      else t.parts.push({ kind: 'activity', items: [it], key: 'act-' + it.key });
      continue;
    }
    t.parts.push(it);
  }
  return out;
}

function renderTimeline(forceBottom) {
  const near = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 80;
  const tl = state.tl;
  if (!tl.items.length) {
    render($timeline, state.cur
      ? html`<p class="quiet-line">Loading…</p>`
      : state.mode === 'coder'
        ? html`<div class="hello"><h2>What should Coder work on?</h2>
          <p class="why">A separate task with the shell and files above, under your rules. Nothing runs until you send.</p></div>`
        : html`<div class="hello"><img class="hello-face" src="${agentIcon(state.settings)}" alt=""><h2>${agentName(state.settings)}</h2></div>`);
    renderSuggestions();
    return;
  }
  renderSuggestions();
  const ts = turns(tl.items);
  const live = tl.state === 'running' || tl.state === 'confirming';
  render($timeline, html`${ts.map((t, i) => {
    const last = i === ts.length - 1;
    const text = t.parts.filter((p) => p.kind === 'assistant').map((p) => p.text).join('\n\n');
    return html`<section class="turn">
      ${t.user ? userHTML(unspoken(t.user.text).text, unspoken(t.user.text).spoken) : ''}
      <div class="reply">
        ${t.parts.map(partHTML)}
        ${last && live && tl.state === 'running' ? html`<div class="working" aria-label="Working"><span class="working-beam"></span>Working…</div>` : ''}
        ${!(last && live) && (text || t.calls.length) ? html`<div class="msg-actions">
          ${text ? html`<button type="button" class="act" data-copy-text="${text}" aria-label="Copy"><sol-icon name="copy"></sol-icon></button>
            <button type="button" class="act" data-read="${i}" aria-label="${reader.key === readKey(i) ? 'Stop reading' : 'Read aloud'}" aria-pressed="${String(reader.key === readKey(i))}"><sol-icon name="${reader.key === readKey(i) ? 'pause' : 'play'}"></sol-icon></button>` : ''}
          ${t.user ? html`${!state.libChat ? html`<button type="button" class="act" data-retry="${unspoken(t.user.text).text}" aria-label="Retry"><sol-icon name="refresh"></sol-icon></button>` : ''}
            <button type="button" class="act" data-edit="${unspoken(t.user.text).text}" aria-label="Edit and send again"><sol-icon name="edit"></sol-icon></button>` : ''}
          ${t.calls.length ? html`<details class="details" data-key="det-${i}" ${isOpen('det-' + i)}><summary>Details</summary>${detailsHTML(t)}</details>` : ''}
        </div>` : ''}
      </div>
    </section>`;
  })}${!live && curMode() === 'coder' ? handoffHTML() : ''}`);
  if (forceBottom || near) $scroll.scrollTop = $scroll.scrollHeight;
}

// userHTML shows a prompt with its attached files as files, not as pasted text.
function userHTML(prompt, spoken = false) {
  const { files, text } = splitAttachments(prompt);
  return html`<div class="msg-user">
    ${spoken ? html`<span class="spoken-tag">Spoken</span>` : ''}
    ${files.length ? html`<div class="sent-files">${files.map((f) => html`<span class="file-pill" title="${f.name}"><sol-icon name="file"></sol-icon><span>${f.name}</span><span class="file-size">${fileSize(bytes(f.text))}</span></span>`)}</div>` : ''}
    ${text ? html`<div class="bubble">${text}</div>` : ''}
  </div>`;
}


// ---------- attachments: text files go into the message ----------

state.files = [];
const bytes = (t) => new TextEncoder().encode(t).length;

// Where attached files go, said before sending: into the message, as text, to the model on the
// device that runs the session.
function filesWhere() {
  const s = state.status || {}, st = state.settings, i = info();
  const device = i?.owner || (st?.host ? st.host_name || 'your other device' : s.node || 'this device');
  return `They go into your message as text, to the model on ${device}.`;
}

function renderFiles() {
  render($('files'), html`${state.files.map((f, i) => html`<span class="file-pill" title="${f.name}, ${fileSize(bytes(f.text))} of text">
      <sol-icon name="file"></sol-icon><span>${f.name}</span><span class="file-size">${fileSize(bytes(f.text))}</span>
      <button type="button" data-unattach="${i}" aria-label="Remove ${f.name}">×</button></span>`)}
    ${state.files.length ? html`<span class="files-where why">${filesWhere()}</span>` : ''}`);
}
// Chat capabilities are reported by the execution device. They are not
// per-conversation switches and never change Sol or platform approvals.
async function loadGrants() {
  try { state.grantInfo = (await call('raygent.grants', {})).grants || []; } catch { state.grantInfo = []; }
}
function chatToolsPanel() {
  const list = state.grantInfo || [];
  return html`<section class="sec"><h2>Chat tools</h2>
    <p class="why">Chat access on the selected runner governs tool approvals. Sol permissions still apply.</p>
    ${list.length ? list.map(g => html`<p class="why" data-capability="${g.name}"><strong>${g.label}</strong> · ${g.available ? g.detail || 'Available' : g.reason || 'Unavailable on this runner'}</p>`)
      : html`<p class="why">Check the runner connection and model setup to see available tools.</p>`}
  </section>`;
}

// The composer's +: the secondary actions, in one menu.
$('plus').addEventListener('click', (e) => {
  e.stopPropagation();
  if (!$menu.hidden && menuAnchor === $('plus')) { hideMenu(); return; }
  popMenu($('plus'), [
    { act: 'drive', icon: 'folder', label: 'Browse SolDrive privately' },
    { act: 'attach', icon: 'file', label: 'Attach a file' },
    { act: 'use-art', icon: 'grid', label: state.arts.length ? 'Use an artifact…' : 'Use an artifact (none in this chat)', disabled: !state.arts.length },
    { act: 'new-coder', icon: 'device', label: 'New coding task…' },
  ], null, { above: true });
});
$('file-in').addEventListener('change', async (e) => {
  const destination = state.files;
  for (const f of e.target.files) {
    if (f.size > 512 * 1024) { toast(`${f.name} is over 512 KB; put it in the working folder instead`, { kind: 'error' }); continue; }
    const text = await f.text();
    if (text.includes('\u0000')) { toast(`${f.name} looks binary; only text files can be attached`, { kind: 'error' }); continue; }
    destination.push({ name: f.name, text });
  }
  e.target.value = '';
  renderFiles();
  renderHead();
});
$('files').addEventListener('click', (e) => {
  const b = e.target.closest('[data-unattach]');
  if (b) { state.files.splice(+b.dataset.unattach, 1); renderFiles(); }
});
function withFiles(text) {
  if (!state.files.length) return text;
  const parts = state.files.map((f) => fileBlock(f.name, f.text));
  return parts.join('\n\n') + '\n\n' + text;
}

function renderSuggestions() {
  let box = $('suggest');
  if (!state.cur) {
    if (!box) { box = document.createElement('div'); box.id = 'suggest'; box.className = 'suggest'; $('compose').before(box); }
    render(box, html`${SUGGESTIONS[state.mode].map((x) => html`<button type="button" class="suggestion" data-example="${x}">${x}</button>`)}`);
  } else if (box) box.remove();
}

function partHTML(p) {
  switch (p.kind) {
    case 'assistant': return assistantHTML(p.text);
    case 'reasoning': return html`<details class="thought" data-key="${p.key}" ${isOpen(p.key)}><summary>Thought</summary><div class="md">${raw(markdown(p.text))}</div></details>`;
    case 'activity': return activityHTML(p);
    case 'confirm': return confirmHTML(p);
    case 'notice': return html`<p class="notice t-${p.tone || 'plain'}">${p.text}
      ${p.retry ? html`<button data-edit="${p.retry}">Review and resend</button>` : ''}</p>`;
    case 'artifact': return artifactCard(p.ref);
    default: return html``;
  }
}

// assistantHTML shows a reply with the artifact blocks it writes folded away: the saved
// artifact gets its own card, so only a short "Writing …" line shows while one streams.
function assistantHTML(text) {
  const previews = {remaining: 4};
  const segs = artifactSegments(text);
  if (segs.length === 1 && segs[0].kind === 'text') return html`<div class="md">${raw(markdown(text, previews))}</div>`;
  return html`${segs.map((s) => {
    if (s.kind === 'text') return s.text.trim() ? html`<div class="md">${raw(markdown(s.text, previews))}</div>` : '';
    return s.done ? '' : html`<p class="art-writing"><sol-icon name="${s.type === 'html' ? 'grid' : 'file'}"></sol-icon>Writing ${s.title}…</p>`;
  })}`;
}

const VERB = { shell: ['Ran', 'command', 'commands'], read: ['Read', 'file', 'files'], list: ['Listed', 'folder', 'folders'],
  write: ['Wrote', 'file', 'files'], edit: ['Edited', 'file', 'files'], fetch: ['Fetched', 'page', 'pages'],
  sol: ['Ran', 'Sol command', 'Sol commands'], delegate: ['Delegated', 'task', 'tasks'],
  web_search: ['Searched', 'the web', 'the web'], web_read: ['Read', 'page', 'pages'],
  tasks: ['Used', 'Tasks action', 'Tasks actions'], calendar: ['Used', 'Calendar action', 'Calendar actions'],
  skill_search: ['Looked up', 'skill', 'skills'], skill_read: ['Read', 'skill', 'skills'], skill_save: ['Saved', 'skill', 'skills'],
  skill_attempt: ['Attempted to save', 'skill', 'skills'], run: ['Ran', 'script', 'scripts'] };

function activityHTML(p) {
  const tools = p.items.filter((i) => i.kind === 'tool');
  const counts = new Map();
  const action = t => t.call.tool === 'skill_save' && t.status !== 'ok' ? 'skill_attempt' : t.call.tool;
  for (const t of tools) counts.set(action(t), (counts.get(action(t)) || 0) + 1);
  const running = tools.some((t) => t.status === 'running');
  const refused = tools.filter((t) => t.status === 'denied').length;
  const failed = tools.filter((t) => t.status === 'error').length;
  let summary;
  if (tools.length === 1) {
    const t = tools[0];
    summary = html`<span class="act-verb">${(VERB[action(t)] || ['Used'])[0]}</span> <code>${callSummary(t.call, 90)}</code>`;
  } else {
    summary = html`${[...counts].map(([tool, n], i) => {
      const v = VERB[tool] || ['Used', tool, tool];
      return html`${i ? ', ' : ''}${i ? v[0].toLowerCase() : v[0]} ${n} ${n === 1 ? v[1] : v[2]}`;
    })}`;
  }
  const saveFailed = tools.some(t => t.call.tool === 'skill_save' && ['denied','error'].includes(t.status));
  return html`${saveFailed ? html`<p class="notice t-warn">Skill save failed. See the tool result below.</p>` : ''}<details class="activity ${running ? 'is-running' : ''}" data-key="${p.key}" ${isOpen(p.key)}>
    <summary><span class="act-icon" aria-hidden="true"></span><span class="act-sum">${summary}</span>
      ${refused ? html`<span class="tag tag-no">${refused} refused</span>` : ''}${failed ? html`<span class="tag tag-err">${failed} failed</span>` : ''}
      ${running ? html`<span class="tag">running</span>` : ''}</summary>
    <div class="act-body">${p.items.map((it) => it.kind === 'tool' ? toolHTML(it) : html`<p class="notice t-warn">${it.text}</p>`)}</div>
  </details>`;
}

function toolHTML(it) {
  const d = it.decision, r = it.result;
  const denied = it.status === 'denied';
  return html`<details class="tool s-${it.status}" data-key="${it.key}" ${isOpen(it.key)}>
    <summary><span class="tool-name">${it.call.tool}</span><span class="tool-sum">${callSummary(it.call)}</span>
      <span class="tool-end">${denied ? 'refused' : r ? fmtMillis(r.millis) : it.status === 'running' ? '…' : ''}</span></summary>
    ${denied && d?.reason ? html`<p class="refusal">${d.reason}</p>` : ''}
    <div class="tool-body">
      <pre class="args">${prettyArgs(it.call.arguments)}</pre>
      ${r ? html`<pre class="out ${r.is_error ? 'err' : ''}">${r.output || '(no output)'}</pre>
        ${r.truncated ? html`<p class="why">Cut short for the model${r.saved_at ? html`; the full output is in <code>${r.saved_at}</code>` : ''}.</p>` : ''}` : ''}
      ${d?.rules?.length ? html`<p class="why">Rule ${d.rules.join(', ')}${d.reason ? `: ${d.reason}` : ''}</p>` : ''}
    </div></details>`;
}

const num = (n) => (n || 0).toLocaleString();

function detailsHTML(t) {
  return html`<div class="det-body">
    ${t.usage ? html`<p class="why">${usageLine(t.usage)}</p>` : ''}
    ${t.calls.map((c) => {
      const u = c.usage;
      const rate = u.millis && u.output ? Math.round(u.output / (u.millis / 1000)) : 0;
      return html`<p class="det-call"><code>${u.model}</code> ${u.role === 'compaction' ? 'summary' : ''}
        ${num(u.input)} in${u.cached != null ? html` (${num(u.cached)} cached)` : ''}, ${num(u.output)} out
        ${u.millis ? html`, ${(u.millis / 1000).toFixed(1)} s` : ''}${rate ? html`, ${rate} tok/s` : ''}${u.first_millis ? html`, first token ${(u.first_millis / 1000).toFixed(1)} s` : ''}
        ${u.cost_usd != null ? html`, $${u.cost_usd.toFixed(5)}` : ''}</p>`;
    })}</div>`;
}

const ANSWER_COPY = { once: 'Allow once', task: 'Allow for this chat', always: 'Always allow', deny: 'Deny' };

function confirmHTML(it) {
  const c = it.confirm;
  if (it.status === 'answered') {
    return html`<p class="notice t-plain">${answerLabel(it.answer)}: <code>${c.call.tool} ${callSummary(c.call, 80)}</code></p>`;
  }
  const busy = state.busy.has(c.id);
  return html`<section class="gate" aria-label="Raygent is waiting for you">
    <p class="gate-q">Allow Raygent to run this?</p>
    <pre class="gate-call"><span class="tool-name">${c.call.tool}</span> ${c.once_only ? c.call.arguments : callSummary(c.call, 400)}</pre>
    ${c.reason ? html`<p class="why">${c.reason}</p>` : ''}
    <div class="answers">${(c.once_only ? ['once','deny'] : ['once', 'task', 'always', 'deny']).map((a) => html`
      <button type="button" class="ans ans-${a}" data-confirm="${c.id}" data-answer="${a}" ${busy ? raw('disabled') : ''}>${ANSWER_COPY[a]}</button>`)}</div>
  </section>`;
}

$timeline.addEventListener('toggle', (e) => {
  const d = e.target;
  if (!(d instanceof HTMLDetailsElement) || !d.dataset.key) return;
  if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key);
}, true);

async function copy(text, btn) {
  try {
    await navigator.clipboard.writeText(text);
    if (btn) { btn.classList.add('done'); setTimeout(() => btn.classList.remove('done'), 1200); }
  } catch { toast('Copy is not available here', { kind: 'error' }); }
}

$timeline.addEventListener('error', (e) => {
  if (e.target.matches?.('img.reply-image')) e.target.replaceWith('Image unavailable · ' + e.target.alt);
}, true);

// WebView does not open target=_blank. Handle Chat and the separate Canvas pane.
document.addEventListener('click', (e) => {
  const a = e.target.closest('.md a, #canvas-links a[data-ext]');
  if (!a || !globalThis.RaygentAndroid?.openLink) return;
  e.preventDefault();
  const url = publicLink(a.href);
  if (url) RaygentAndroid.openLink(url.href);
});

document.addEventListener('click', async (e) => {
  const ex = e.target.closest('[data-example]');
  if (ex) { dictating.discard(); $text.value = ex.dataset.example; autosize(); $text.focus(); return; }
  const cc = e.target.closest('[data-copy-code]');
  if (cc) { copy(cc.closest('.codeblock').querySelector('code').textContent, cc); return; }
  const ct = e.target.closest('[data-copy-text]');
  if (ct) { copy(ct.dataset.copyText, ct); return; }
  const rd = e.target.closest('[data-read]');
  if (rd) { readReply(Number(rd.dataset.read)); return; }
  const ed = e.target.closest('[data-edit]');
  if (ed) {
    dictating.discard();
    // Edit sends a new message; the earlier turn stays where it is, so nothing is lost.
    const { files, text } = splitAttachments(ed.dataset.edit);
    state.files = files;
    renderFiles();
    $text.value = text;
    autosize();
    $text.focus();
    $text.setSelectionRange(text.length, text.length);
    toast('Edit it and send. It goes as a new message; the earlier one stays above.');
    return;
  }
  const rt = e.target.closest('[data-retry]');
  if (rt && state.cur) {
    if (state.sending || state.libChat) return;
    state.sending = true;
    try { await sendFollowUp(state.cur, rt.dataset.retry); }
    catch (err) { fail(new Error('Send not confirmed. Check the chat before retrying. ' + err.message)); }
    finally { state.sending = false; }
    return;
  }
  const b = e.target.closest('[data-confirm]');
  if (b && state.cur) {
    const id = b.dataset.confirm;
    state.busy.add(id);
    renderTimeline(false);
    try { await call('raygent.confirm', { session: state.cur, id, answer: b.dataset.answer }); } catch (err) { fail(err); } finally { state.busy.delete(id); renderTimeline(false); }
  }
});

$cancel.addEventListener('click', async () => {
  if (!state.cur) return;
  try { await call('raygent.cancel', { session: state.cur }); } catch (e) { fail(e); }
});
// ---------- artifacts and the canvas ----------
// An artifact is a typed, saved document attached to a turn; the canvas previews a saved
// revision. HTML runs only in a sandboxed frame served with its own CSP (opaque origin, no
// network, no forms, no pop-ups, no app APIs). The Android app injects its bridge into every
// frame, so there HTML is shown as source with a download, never run.

const ANDROID = !!globalThis.RaygentAndroid;
const $canvas = $('canvas'), $cbody = $('canvas-body');
// Keyboard-safe height: where the browser doesn't resize the layout for the soft keyboard
// (interactive-widget=resizes-content), follow the visual viewport instead.
if (globalThis.visualViewport) {
  const vv = globalThis.visualViewport;
  const fit = () => {
    const h = Math.round(vv.height);
    if (vv.scale > 1.01 || Math.abs(h - innerHeight) < 2) document.documentElement.style.removeProperty('--app-h');
    else document.documentElement.style.setProperty('--app-h', h + 'px');
  };
  vv.addEventListener('resize', fit);
  fit();
}

let artsRequest = 0;
async function loadArts(id) {
  const request = ++artsRequest;
  let artifacts;
  try {
    const out = await call('raygent.artifacts', { session: id });
    artifacts = out.artifacts || [];
  } catch { artifacts = []; }
  if (request !== artsRequest || state.cur !== id) return;
  state.arts = artifacts;
  renderHead();
}

function artifactCard(ref) {
  const open = state.canvas && state.canvas.id === ref.id;
  return html`<div class="art-card ${open ? 'is-open' : ''}">
    <span class="art-icon" aria-hidden="true"><sol-icon name="${ref.kind === 'html' ? 'grid' : 'file'}"></sol-icon></span>
    <span class="art-text"><span class="art-title">${ref.title || 'Untitled'}</span>
      <span class="why">${ref.kind === 'html' ? 'Interactive page' : 'Document'} · version ${ref.rev}</span></span>
    <button type="button" class="mini mini-go" data-art-open="${ref.id}">${open ? 'Showing' : 'Open'}</button>
  </div>`;
}

let canvasRequest = 0;
async function openCanvas(id, rev = 0) {
  const request = ++canvasRequest;
  try {
    const out = await call('raygent.artifact', { id, rev });
    if (request !== canvasRequest) return;
    const was = state.tabs.find((t) => t.id === id);
    state.canvas = { id, rev: out.rev, meta: out.artifact, content: out.content, source: was ? !!was.source : false };
    syncTab();
  } catch (err) { fail(err); return; }
  showCanvas();
  renderCanvas();
  renderTimeline(false);
  $('canvas-close').focus({ preventScroll: true });
}

// showCanvas opens the canvas: beside the chat on wide screens, docked above the composer on
// narrow ones (full height first; the size button shares the room with the conversation).
const WIDE = matchMedia('(min-width: 1100px)');
function showCanvas() {
  if ($canvas.hidden) setCanvasSize('full');
  $canvas.hidden = false;
  $app.dataset.canvas = 'open';
}
function setCanvasSize(v) {
  $app.dataset.canvasSize = v;
  const b = $('canvas-size');
  b.setAttribute('aria-pressed', v === 'peek' ? 'true' : 'false');
  b.setAttribute('aria-label', v === 'peek' ? 'Give the canvas the whole space' : 'Show the chat too');
}
$('canvas-size').addEventListener('click', () => {
  setCanvasSize($app.dataset.canvasSize === 'peek' ? 'full' : 'peek');
  if ($app.dataset.canvasSize === 'peek') $scroll.scrollTop = $scroll.scrollHeight;
});

// ---- canvas tabs: several artifacts open at once; each keeps its version and source/preview
// choice while you switch (the page itself reloads when you come back to it).
function syncTab() {
  const c = state.canvas;
  if (!c || c.changes) return;
  let t = state.tabs.find((x) => x.id === c.id);
  if (!t) { t = { id: c.id }; state.tabs.push(t); }
  Object.assign(t, { rev: c.rev, title: c.meta.title || 'Untitled', kind: c.meta.kind, source: c.source });
  renderTabs();
}
function renderTabs() {
  const el = $('canvas-tabs');
  el.hidden = state.tabs.length < 2;
  if (el.hidden) { render(el, html``); return; }
  const cur = state.canvas && !state.canvas.changes ? state.canvas.id : null;
  render(el, html`${state.tabs.map((t) => html`<span class="ctab ${t.id === cur ? 'is-on' : ''}">
    <button type="button" role="tab" class="ctab-b" data-tab="${t.id}" aria-selected="${t.id === cur ? 'true' : 'false'}" tabindex="${t.id === cur ? '0' : '-1'}" title="${t.title}">${t.title}</button>
    <button type="button" class="ctab-x" data-tab-close="${t.id}" aria-label="Close ${t.title}" tabindex="-1">×</button></span>`)}`);
  el.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
}
function closeTab(id) {
  const i = state.tabs.findIndex((t) => t.id === id);
  if (i < 0) return;
  const wasCur = state.canvas?.id === id;
  state.tabs.splice(i, 1);
  if (!state.tabs.length) { closeCanvas(); return; }
  if (wasCur) { const n = state.tabs[Math.min(i, state.tabs.length - 1)]; openCanvas(n.id, n.rev); } else renderTabs();
}
$('canvas-tabs').addEventListener('click', (e) => {
  const x = e.target.closest('[data-tab-close]');
  if (x) { closeTab(x.dataset.tabClose); return; }
  const b = e.target.closest('[data-tab]');
  if (b) { const t = state.tabs.find((y) => y.id === b.dataset.tab); if (t) openCanvas(t.id, t.rev); }
});
$('canvas-tabs').addEventListener('keydown', (e) => {
  const tabs = [...$('canvas-tabs').querySelectorAll('[data-tab]')];
  const i = tabs.indexOf(document.activeElement);
  if (i < 0) return;
  let n = -1;
  if (e.key === 'ArrowRight') n = (i + 1) % tabs.length;
  else if (e.key === 'ArrowLeft') n = (i + tabs.length - 1) % tabs.length;
  else if (e.key === 'Home') n = 0;
  else if (e.key === 'End') n = tabs.length - 1;
  else if (e.key === 'Delete' || (e.key === 'Backspace' && e.ctrlKey)) { e.preventDefault(); closeTab(tabs[i].dataset.tab); return; }
  if (n < 0) return;
  e.preventDefault();
  const t = state.tabs.find((y) => y.id === tabs[n].dataset.tab);
  if (t) openCanvas(t.id, t.rev).then(() => $('canvas-tabs').querySelector('[aria-selected="true"]')?.focus());
});

function closeCanvas() {
  canvasRequest++;
  if (!state.canvas) return;
  state.tabs = [];
  renderTabs();
  render($('canvas-links'), html``);
  $('canvas-links').hidden = true;
  state.canvas = null;
  $canvas.hidden = true;
  delete $app.dataset.canvas;
  delete $app.dataset.canvasSize;
  render($cbody, html``); // unloads the frame, which stops its scripts
  previewLive = null;
  renderTimeline(false);
}

function renderCanvas() {
  const c = state.canvas;
  if (!c) return;
  $('canvas-saved').hidden = true;
  if (c.changes) { renderChanges(); return; }
  for (const id of ['canvas-rev', 'canvas-source', 'canvas-download', 'canvas-copy', 'canvas-use', 'canvas-drive']) $(id).hidden = false;
  const m = c.meta, html_ = m.kind === 'html';
  $('canvas-title').textContent = m.title || 'Untitled';
  $('canvas-kind').textContent = html_ ? 'HTML' : 'Markdown';
  render($('canvas-rev'), html`${[...m.revs].reverse().map((r) => html`<option value="${r.n}" ${r.n === c.rev ? raw('selected') : ''}>Version ${r.n}${r.n === m.rev ? ' (latest)' : ''}${r.note && r.note !== 'created' ? ` · ${r.note}` : ''}</option>`)}`);
  $('canvas-restore').hidden = c.rev === m.rev;
  renderLinks(c);
  $('canvas-browser').hidden = !(ANDROID && html_);
  syncTab();
  const src = $('canvas-source');
  src.setAttribute('aria-pressed', c.source ? 'true' : 'false');
  src.setAttribute('aria-label', c.source ? 'Show preview' : 'Show source');
  if (c.source) {
    render($cbody, html`<pre class="art-source"><code>${c.content}</code></pre>`);
  } else if (!html_) {
    render($cbody, html`<div class="md art-md">${raw(markdown(c.content))}</div>`);
  } else if (ANDROID) {
    render($cbody, html`<p class="notice t-warn art-note">Interactive pages don't run in the Android app yet, to keep them separate from your chats and permissions. Review the source before opening it externally.</p>
      <pre class="art-source"><code>${c.content}</code></pre>`);
  } else {
    // No allow-same-origin: the page gets an opaque origin, so it can't reach this app,
    // its cookies or its storage. The server's CSP repeats the sandbox and blocks the network.
    render($cbody, html`<p id="art-static" class="notice t-warn art-note" hidden>Scripts are blocked in this preview here, so it is static. Download it to use it in a browser.</p>
      <iframe class="art-frame" title="${m.title || 'Artifact'}" sandbox="allow-scripts" referrerpolicy="no-referrer"
      src="/api/artifacts/${enc(c.id)}/${c.rev}/view"></iframe>`);
    watchPreview($cbody.querySelector('.art-frame'));
  }
}

// "Open externally": the web links the artifact contains, as ordinary links the person clicks
// here (a user gesture in the app, not something the preview does: its sandbox has no pop-ups
// and no navigation). They open in the browser with no opener and no referrer. On Android the
// app opens the system browser itself, only for public web links.
function renderLinks(c) {
  const el = $('canvas-links');
  const links = webLinks(c.content, c.meta.kind);
  el.hidden = !links.length;
  if (!links.length) { render(el, html``); return; }
  render(el, html`<details ${c.meta.kind === 'html' ? raw('open') : ''}><summary>Links in this ${c.meta.kind === 'html' ? 'page' : 'document'} (${links.length})</summary>
    <ul class="link-list">${links.map((l) => html`<li><a href="${l.href}" target="_blank" rel="noopener noreferrer nofollow external" referrerpolicy="no-referrer" data-ext>${l.label}</a></li>`)}</ul>
    <p class="why">Opens in your browser, outside Raygent.</p></details>`);
}
$('canvas-browser').addEventListener('click', () => {
  const c = state.canvas;
  if (!c || c.changes || c.meta.kind !== 'html' || !ANDROID) return;
  RaygentAndroid.openInBrowser(c.content);
});

// watchPreview waits for the probe the server appends to a preview. Only that one message,
// from that frame, is read, and all it does is hide the "static" note.
let previewLive = null;
function watchPreview(frame) {
  previewLive = { frame, live: false };
  const mine = previewLive;
  frame.addEventListener('load', () => setTimeout(() => {
    if (previewLive === mine && !mine.live) { const n = $('art-static'); if (n) n.hidden = false; }
  }, 1500), { once: true });
}
addEventListener('message', (e) => {
  if (previewLive && e.source === previewLive.frame.contentWindow && e.data && e.data.raygentPreview === 'live') previewLive.live = true;
});

function downloadArtifact() {
  const c = state.canvas;
  if (!c || c.changes) return;
  const blob = new Blob([c.content], { type: c.meta.kind === 'html' ? 'text/html' : 'text/markdown' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = artifactFileName(c.meta.title, c.meta.kind);
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}

// ---------- the Coder workspace: branch, changes and diffs ----------
// Everything here only reads the folder (raygent.workspace, raygent.workspace_diff), on whichever
// device runs the session. Raygent never commits, discards or pushes from this view.

let wsGen = 0;
async function loadWorkspace(id) {
  const gen = ++wsGen;
  try {
    const ws = await call('raygent.workspace', id ? { session: id } : {});
    if (gen !== wsGen || state.cur !== id) return;
    state.ws = ws;
  } catch (err) {
    if (gen !== wsGen || state.cur !== id) return;
    state.ws = { error: err?.message || String(err), files: [] };
  }
  renderHead();
  renderTimeline(false);
  if (state.canvas?.changes) renderCanvas();
}

let wsTimer = 0;
function wsSoon(id) {
  clearTimeout(wsTimer);
  wsTimer = setTimeout(() => { if (state.cur === id) loadWorkspace(id); }, 400);
}

function branchChip() {
  const ws = state.ws;
  if (!ws) return '';
  if (ws.error) return html`<span class="cb-item" title="${ws.error}"><sol-icon name="alert"></sol-icon>Changes unavailable</span>`;
  if (!ws.repo) return ws.note ? html`<span class="cb-item" title="${ws.note}"><sol-icon name="info"></sol-icon>Not a git repository</span>` : '';
  const n = taskChangeCount(ws);
  const what = ws.since && !ws.since.unreadable ? (n ? `${n} changed in this task` : 'no changes in this task') : (n ? `${n} changed` : 'clean');
  return html`<button type="button" class="cb-item cb-branch" data-changes title="Show changes">
    <sol-icon name="tag"></sol-icon><span class="cb-br">${ws.branch || (ws.head ? 'detached ' + ws.head.slice(0, 7) : 'no commits')}</span>
    <span class="cb-count ${n ? 'has' : ''}">${what}${ws.more ? '+' : ''}</span></button>`;
}

// handoffHTML is the end-of-run summary under the last Coder turn: what the folder shows now,
// compared with how the task found it.
function handoffHTML() {
  if (!state.cur || state.tl.lastSeq === 0) return '';
  const h = handoff(state.ws);
  if (!h) return '';
  const shown = h.files.slice(0, 6);
  return html`<section class="handoff" aria-label="Handoff">
    <div class="handoff-head"><sol-icon name="check"></sol-icon><strong>Handoff</strong><span class="why">as the folder is now</span></div>
    <p>${h.lines.join(' ')}</p>
    ${shown.length ? html`<ul class="handoff-files">${shown.map((f) => html`<li><button type="button" class="linkish" data-diff="${f.path}"><code>${f.path}</code></button> <span class="why">${statusWord(f.status)}</span></li>`)}
      ${h.files.length > shown.length ? html`<li class="why">and ${h.files.length - shown.length} more</li>` : ''}</ul>` : ''}
    <div class="row-actions"><button type="button" class="mini mini-go" data-changes>Review changes</button></div>
  </section>`;
}

async function openChanges(path = null) {
  if (!state.canvas?.changes) state.canvas = { changes: true, path: null, diff: null };
  showCanvas();
  if (!state.ws) await loadWorkspace(state.cur);
  if (path) await showDiff(path);
  else renderCanvas();
  renderTimeline(false);
  $('canvas-close').focus({ preventScroll: true });
}

async function showDiff(path) {
  const c = state.canvas;
  if (!c?.changes) return;
  c.path = path;
  c.diff = { loading: true };
  renderCanvas();
  try {
    const d = await call('raygent.workspace_diff', state.cur ? { session: state.cur, path } : { path });
    if (state.canvas !== c || c.path !== path) return;
    c.diff = d;
  } catch (err) {
    if (state.canvas !== c || c.path !== path) return;
    c.diff = { error: err?.message || String(err) };
  }
  renderCanvas();
  $cbody.querySelector('.diff-view')?.scrollIntoView({ block: 'nearest' });
}

const ORIGIN_GROUPS = [
  ['task', 'Changed in this task'],
  ['both', 'Changed before and again in this task'],
  ['before', 'Already changed before this task'],
  ['all', 'Changed since the last commit'],
];

// copyPatch puts the task's own changes (not the ones that were there before it) on the
// clipboard as one patch; where the clipboard can't be written it downloads the file instead.
async function copyPatch() {
  const g = changeGroups(state.ws || { files: [] }), id = state.cur, files = g.task;
  if (!files.length) return;
  const diffs = await Promise.all(files.slice(0, 100).map(async (f) => {
    try { return { ...(await call('raygent.workspace_diff', id ? { session: id, path: f.path } : { path: f.path })), path: f.path }; }
    catch (err) { return { path: f.path, error: err?.message || String(err) }; }
  }));
  const { text, skipped } = patchOf(diffs);
  if (files.length > 100) skipped.push(`${files.length - 100} more`);
  if (!text) { toast(`Nothing to put in a patch: ${skipped.join(', ')} can't be written as text.`, { kind: 'error' }); return; }
  let left = skipped.length ? ` Left out (binary or too long): ${skipped.join(', ')}.` : '';
  if (g.both.length) left += ` ${g.both.length === 1 ? 'One file' : `${g.both.length} files`} you had changed before the task ${g.both.length === 1 ? 'isn\'t' : 'aren\'t'} in it.`;
  try {
    await navigator.clipboard.writeText(text);
    toast(`Copied a patch of ${files.length - skipped.length} file${files.length - skipped.length === 1 ? '' : 's'}. Apply it with git apply.${left}`);
  } catch {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([text], { type: 'text/x-diff' }));
    a.download = 'raygent-changes.patch';
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    toast(`The clipboard isn't available here, so the patch was downloaded.${left}`);
  }
}

function renderChanges() {
  $('canvas-browser').hidden = $('canvas-links').hidden = $('canvas-tabs').hidden = true;
  const c = state.canvas, ws = state.ws;
  $('canvas-title').textContent = 'Changes';
  $('canvas-kind').textContent = ws?.branch || 'Coder';
  for (const id of ['canvas-rev', 'canvas-restore', 'canvas-source', 'canvas-download', 'canvas-copy', 'canvas-use', 'canvas-drive']) $(id).hidden = true;
  if (!ws) { render($cbody, html`<p class="quiet-line art-note">Loading…</p>`); return; }
  if (ws.error || !ws.repo) {
    render($cbody, html`<p class="notice t-warn art-note">${ws.error || ws.note || 'No repository here.'}</p>`);
    return;
  }
  const g = changeGroups(ws);
  const d = c.diff;
  render($cbody, html`<div class="changes">
    <p class="why changes-where"><code>${ws.repo}</code>${ws.head ? html` · ${ws.head.slice(0, 7)}` : ''}${ws.since?.unreadable ? ' · this session has no starting point, so earlier changes are mixed in' : ''}</p>
    ${ws.files.length ? '' : html`<p class="quiet-line">No changes since the last commit.</p>`}
    ${ORIGIN_GROUPS.filter(([k]) => g[k].length).map(([k, label]) => html`<h3 class="changes-group">${label} <span class="why">${g[k].length}</span></h3>
      <ul class="changes-list">${g[k].map((f) => html`<li><button type="button" class="change ${c.path === f.path ? 'is-open' : ''}" data-diff="${f.path}" aria-current="${c.path === f.path ? 'true' : 'false'}">
        <span class="change-st st-${f.status}">${statusWord(f.status)}</span><code class="change-path">${f.path}</code>${f.from ? html`<span class="why">from ${f.from}</span>` : ''}</button></li>`)}</ul>`)}
    ${ws.more ? html`<p class="why">Only the first ${ws.files.length} changes are listed.</p>` : ''}
    ${ws.since?.cleaned?.length ? html`<p class="why">Back to the last commit since the task started: ${ws.since.cleaned.join(', ')}</p>` : ''}
    ${d ? html`<div class="diff-view" aria-label="Diff of ${c.path}">
      <div class="diff-head"><code>${c.path}</code>${d.added || d.removed ? html`<span class="diff-n"><span class="diff-plus">+${d.added}</span> <span class="diff-minus">−${d.removed}</span></span>` : ''}</div>
      ${d.loading ? html`<p class="quiet-line">Loading…</p>`
        : d.error ? html`<p class="notice t-warn">${d.error}</p>`
        : d.binary ? html`<p class="why">Binary file; there's no text diff to show.</p>`
        : !d.text ? html`<p class="why">No text changes.</p>`
        : html`${d.origin === 'both' ? html`<p class="why">This file had your changes before the task too; the diff shows everything since the last commit.</p>` : ''}
          <pre class="diff">${diffLines(d.text).map((l) => html`<span class="dl dl-${l.kind}">${l.text || ' '}</span>`)}</pre>
          ${d.truncated ? html`<p class="why">The diff is cut here because it is long.</p>` : ''}`}
    </div>` : ''}
    <div class="row-actions"><button type="button" class="mini" data-ws-refresh>Refresh</button>
      ${g.task.length ? html`<button type="button" class="mini" data-ws-patch>Copy this task's changes as a patch</button>` : ''}</div>
    <p class="why">Raygent doesn't commit, discard or push; that stays with you.</p>
  </div>`);
}

document.addEventListener('click', (e) => {
  const ch = e.target.closest('[data-changes]');
  if (ch) { openChanges(); return; }
  const df = e.target.closest('[data-diff]');
  if (df) { if (state.canvas?.changes) showDiff(df.dataset.diff); else openChanges(df.dataset.diff); return; }
  if (e.target.closest('[data-ws-refresh]')) loadWorkspace(state.cur);
  if (e.target.closest('[data-ws-patch]')) copyPatch();
});

$('canvas-close').addEventListener('click', closeCanvas);
$('canvas-download').addEventListener('click', downloadArtifact);
$('canvas-source').addEventListener('click', () => { if (state.canvas && !state.canvas.changes) { state.canvas.source = !state.canvas.source; renderCanvas(); } });
$('canvas-rev').addEventListener('change', (e) => { if (state.canvas && !state.canvas.changes) openCanvas(state.canvas.id, +e.target.value); });
$('canvas-restore').addEventListener('click', async () => {
  const c = state.canvas;
  if (!c || c.changes) return;
  try {
    const out = await call('raygent.artifact_restore', { id: c.id, rev: c.rev });
    toast(`Restored version ${c.rev} as version ${out.artifact.rev}.`);
    await openCanvas(c.id, out.artifact.rev);
    if (state.cur) loadArts(state.cur);
  } catch (err) { fail(err); }
});
// Save to Drive: the shown version becomes a plain file in the owner's Sol Drive (the Files app
// writes it, Sol authorizes it). The toast names the saved path; a failure says whether to retry.
$('canvas-drive').addEventListener('click', async () => {
  const c = state.canvas;
  if (!c || c.changes) return;
  const b = $('canvas-drive');
  b.disabled = true;
  try {
    const out = await call('raygent.artifact_to_drive', { id: c.id, rev: c.rev });
    const { path, link } = out.saved;
    toast(`Saved to your Drive: ${path}`);
    if (typeof link !== 'string' || !link.startsWith('#/')) return;
    let url = '';
    if (!ANDROID) {
      try {
        const nav = await (await fetch('/_sol/nav')).json();
        const target = new URL(nav.apps.find((x) => x.id === 'files').url);
        if (target.hostname === 'files.localhost' && target.protocol === 'http:') { target.hash = link; url = target.href; }
      } catch { /* the path remains useful when nav is unavailable */ }
    }
    if (state.canvas !== c) return;
    const saved = $('canvas-saved');
    saved.hidden = false;
    render(saved, html`Saved · ${url ? html`<a href="${url}" rel="noopener noreferrer" target="_blank">${path}</a>`
      : ANDROID ? html`<button class="mini" type="button">Open in Files · ${path}</button>` : path}`);
    const openFile = saved.querySelector('button');
    if (openFile) openFile.onclick = () => RaygentAndroid.openFile(link);
  } catch (err) { fail(err); } finally { b.disabled = false; }
});
$('canvas-copy').addEventListener('click', async () => {
  const c = state.canvas;
  if (!c || c.changes) return;
  try {
    const out = await call('raygent.artifact_duplicate', { id: c.id, rev: c.rev });
    toast(`Copied to “${out.artifact.title}”. The original is unchanged.`);
    await openCanvas(out.artifact.id);
    if (state.cur) loadArts(state.cur);
  } catch (err) { fail(err); }
});
// Use in chat: the shown version goes into the next message as an attached file, exactly as
// a file from disk would. Nothing is sent until the owner sends.
$('canvas-use').addEventListener('click', () => {
  const c = state.canvas;
  if (!c || c.changes) return;
  useInChat(c);
  if (!WIDE.matches) closeCanvas();
});
function useInChat(c) {
  if (bytes(c.content) > 512 * 1024) { toast('This artifact is over 512 KB, too big to attach to a message.', { kind: 'error' }); return; }
  const name = artifactFileName(c.meta.title, c.meta.kind);
  state.files = state.files.filter((f) => f.name !== name);
  state.files.push({ name, text: c.content });
  renderFiles();
  renderHead();
  keepDraft();
  $text.focus();
  toast(`${name} (version ${c.rev}) is attached to your next message.`);
}
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && state.canvas && $menu.hidden && $mm.hidden && !drawerOpen() && !document.querySelector('sol-dialog > dialog[open]')) closeCanvas();
});

// showArtsMenu lists this chat's artifacts: to open one, or (from the +) to attach one to the
// next message, exactly as Use in chat does.
function showArtsMenu(anchor, { attach = false } = {}) {
  const items = [...state.arts].reverse().map((a) => ({ act: attach ? 'attach-art' : 'art', arg: a.id, icon: a.kind === 'html' ? 'grid' : 'file', label: a.title || 'Untitled' }));
  if (items.length) popMenu(anchor, items, null, { above: attach });
}
async function attachArtifact(id) {
  const gen = state.gen;
  try {
    const out = await call('raygent.artifact', { id, rev: 0 });
    // The picker belongs to the conversation in which it was opened.
    if (gen !== state.gen) return;
    useInChat({ id, rev: out.rev, meta: out.artifact, content: out.content });
  } catch (err) { if (gen === state.gen) fail(err); }
}

document.addEventListener('click', (e) => {
  const b = e.target.closest('[data-art-open]');
  if (!b) return;
  if (!$menu.hidden) hideMenu();
  openCanvas(b.dataset.artOpen);
});

// readKey names a reply by its session and turn, so switching chats never shows the wrong one playing.
function readKey(i) { return `${state.cur || ''}#${i}`; }
async function readReply(i) {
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

// ---------- voice calls ----------
// Voice is the existing chat, with mic capture and reply audio. The selected Raygent
// host runs the bundled speech engines; the browser/WebView only handles audio I/O.
const voice = {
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

let live, lastLive, liveDevice;
const liveSelected = () => localStorage.getItem('raygent.callProvider') === 'live';
const canDispatch = () => state.cur && info() && !info().archived && !state.libChat && curMode() === 'chat' && !linkedCoder(state.cur);
$('live-back').onclick = () => $('live-dialog').close();
$('live-local').onclick = () => {
  $('live-dialog').close();
  if (!voice.on && !phoneCall && !dictating.active) startCall();
};
$('live-start').onclick = () => {
  $('live-dialog').close();
  if (!liveSelected() || voice.on || phoneCall || dictating.active || document.hidden) return;
  if (!state.settings || (state.settings.host || '') !== liveDevice) return toast('Runner changed. Reopen Live to confirm.');
  if (!isSecureContext || !navigator.mediaDevices?.getUserMedia || !globalThis.RTCPeerConnection)
    return toast('Live needs HTTPS or localhost and WebRTC. Choose local voice in Settings.');
  reader.stop();
  const session = new LiveCall(() => {
    if (live !== session) return;
    if (session.stopped) { endCall(); return; }
    voice.phase = session.ready ? 'live' : 'starting';
    renderCall();
  }, message => {
    if (live === session) endCall();
    if (message) toast(message);
  });
  lastLive = {fragments:session.fragments};
  live = session;
  Object.assign(voice, {on:true, phase:'starting', muted:false, waiting:false, session:state.cur});
  renderCall();
  session.start(liveDevice);
};

function livePanel() {
  const child = linkedCoder(voice.session);
  if (child) live.job = child.id;
  const status = child?.coder_status;
  const pending = !!live.request && !live.job;
  $('call-mute').disabled = !live.ready || !!live.muting;
  const activity = live.muting ? 'Updating mic…' : voice.muted ? 'Muted' :
    Date.now() - live.heardAt < 900 ? 'Hearing you' : 'Listening';
  $('call-phase').textContent = 'GPT-Live · ' + (live.ready ? activity : 'Connecting') + ' · ' + live.seconds + '/300 s';
  $('call-heard').textContent = live.input ? 'You · ' + live.input.slice(-160) : '';
  $('live-output').textContent = live.output ? 'Live · ' + live.output.slice(-160) : '';
  const idle = Math.floor((performance.now() - live.lastActivity) / 1000);
  $('call-note').textContent = idle >= 70 ? 'Idle · closing in ' + (90 - idle) + ' s. Speak to continue.' :
    '$0.05/min even muted · End keeps Coder running';
  $('live-review').hidden = !pending || !canDispatch() || !live.input.trim() || startingCoders.has(state.cur);
  $('live-cancel').hidden = !child || !['running','confirming'].includes(status);
  const wantsStop = /\bstop that job[.!?\s]*$/i.test(live.input);
  $('live-cancel').disabled = !!live.cancelling;
  $('live-cancel').textContent = live.cancelling ? 'Cancellation requested…' :
    wantsStop ? 'Confirm · cancel Coder task' : 'Cancel Coder task';
  $('live-task').textContent = child ? 'Linked Coder · ' + status :
    live.job ? 'Check Coder in history for the latest status.' :
    pending ? (canDispatch() ? 'Review the spoken request before starting work.' : 'Use an existing owner Chat without a linked task to start Coder.') : '';
  if (child) live.status(status);
  else if (pending) live.status('review');
}
$('live-review').onclick = () => {
  if (live?.request && canDispatch() && live.input.trim()) reviewCoder(state.cur, live);
};
$('dispatch-end').onclick = () => endCall();
$('live-cancel').onclick = async () => {
  const child = live && linkedCoder(voice.session);
  if (!child || !['running','confirming'].includes(child.coder_status)) return;
  const session = live;
  if (session.cancelling || session.job !== child.id) return;
  session.cancelling = true;
  session.lastActivity = performance.now();
  renderCall();
  try { await call('raygent.cancel', {session:child.id}); }
  catch (e) {
    session.cancelling = false;
    if (live === session) renderCall();
    fail(e);
  }
};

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
  $('live-panel').hidden = !live;
  $('call-sounds').hidden = $('call-view').hidden = !!live;
  if (live) { bg.hidden = true; livePanel(); }
  $app.dataset.callView = !live && voice.focus ? 'focus' : 'bar';
  $('call-view').setAttribute('aria-pressed', String(voice.focus));
  $('call-view').textContent = voice.focus ? 'Show chat' : 'Focus';
  if (voice.phase !== 'listening') setLevel(0);
  showAgentIcon();
  $('call-sounds').setAttribute('aria-pressed', String(voice.sounds));
  $('call-sounds').textContent = voice.sounds ? 'Sounds on' : 'Sounds off';
  $('voice').setAttribute('aria-label', voice.on ? 'End voice call' : 'Start a voice call');
}

function usesKokoro() {
  return localStorage.getItem('raygent.voice') === 'kokoro';
}

function voiceParts(text) {
  return speechParts(text, usesKokoro());
}

async function voiceFetch(route, init = {}) {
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
function endCall() {
  if (live) {
    const closing = live;
    live = null;
    if (dispatch?.live === closing) { dispatch = null; $('dispatch-dialog').close(); }
    closing.stop();
  }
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
  if (live) { if (document.hidden) endCall(); return; }
  if (document.hidden && globalThis.RaygentAndroid && !voice.background) endCall();
  else if (!document.hidden && voice.audio.ctx.state === 'suspended') voice.audio.ctx.resume().catch(() => {});
});
// The native app calls this when it goes to the background.
globalThis.raygentEndVoice = () => {
  dictating.discard();
  if (voice.on && (live || voice.nativeCall || voice.phase !== 'starting')) endCall();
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

async function said(text) {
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
      const out = await call('raygent.start', { ...newTask(prompt), request_id: requestID() });
      if (voice.audio !== audio) return true;
      Object.assign(voice, { session: out.session, afterSeq: 0, waiting: true });
      open(out.session);
    } else {
      Object.assign(voice, { session: state.cur, afterSeq: state.tl.lastSeq, waiting: true });
      await call('raygent.prompt', { session: state.cur, text: spokenPrompt(text), request_id: requestID() });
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
function voiceSaw(id, ev) {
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
let phoneCall = null, phoneIntent = '', phoneStop = '', checkingPhone = false;
const dictating = dictation({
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
  if (liveSelected()) {
    if (!state.settings) await loadSettings(false);
    if (!state.settings || voice.on || phoneCall || dictating.active || document.hidden) return;
    liveDevice = state.settings.host || '';
    if (!liveDevice && state.settings.client_only) return toast('Choose a paired runner first.');
    $('live-runner').textContent = 'Using the main OpenAI API key on ' +
      (liveDevice ? state.settings.host_name || liveDevice : 'this device') + '.';
    $('live-scope').textContent = canDispatch() ? 'Project work available in this Chat after approval.' :
      linkedCoder(state.cur) ? 'This Chat already has a linked Coder task. Live will report its status.' :
      'Conversation only. Open an existing owner Chat to delegate project work.';
    $('live-dialog').show();
    return;
  }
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
  if (live) { live.mute(voice.muted); renderCall(); return; }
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

// ---------- the model dropdown ----------
// One searchable list for two places: the composer's chip switches the main model now
// (raygent.set_model); a settings picker fills its form's model field for the endpoint that
// form has selected (nothing is saved until Save). Keys: type to filter, Up/Down, Enter, Escape.

const $mm = $('model-menu');
const models = { list: null, current: '', error: '', sel: 0 };
let mmFor = null; // null: the chat chip; { role, form, anchor }: a settings picker

async function openModelMenu() {
  const session = state.cur;
  if (!session || state.libChat) { openSettings(); return; }
  mmFor = null;
  Object.assign(models, { session, sel: 0, list: null, error: '', current: '', effort: '', efforts: [] });
  placeModelMenu($('model-chip'), true);
  $('model-filter').value = '';
  $('model-filter').focus();
  renderModels();
  try {
    const out = await call('raygent.chat_control', { session, op: 'model' });
    if (models.session !== session) return;
    Object.assign(models, { list: out.models || [], current: out.current, error: out.notice || '', effort: out.effort || '', efforts: out.efforts || [] });
  } catch (e) {
    if (models.session !== session) return;
    models.error = e.message; models.list = [];
  }
  if (mmFor || $mm.hidden || state.cur !== session) return;
  renderModels();
  placeModelMenu($('model-chip'), true);
}

function placeModelMenu(anchor, above) {
  const r = anchor.getBoundingClientRect();
  $mm.hidden = false;
  $mm.style.left = Math.max(8, Math.min(above ? r.right - $mm.offsetWidth : r.left, innerWidth - $mm.offsetWidth - 8)) + 'px';
  const h = $mm.offsetHeight;
  const top = above || r.bottom + h + 8 > innerHeight ? r.top - h - 6 : r.bottom + 4;
  $mm.style.top = Math.max(8, top) + 'px';
}

// The options in view: the chat's list, or a picker's (with its saved model kept).
function menuOptions() {
  const q = $('model-filter').value;
  if (!mmFor) {
    const l = models.list || [], ql = q.trim().toLowerCase();
    const vis = (ql ? l.filter((m) => m.toLowerCase().includes(ql)) : l).map((m) => ({ id: m, listed: true }));

    return vis;
  }
  const c = cats.state[mmFor.role];
  return pickerOptions(c?.models || [], formModel(mmFor.form), q);
}

const effortNames = { none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium', high: 'High', xhigh: 'Extra high', max: 'Max' };
function renderModels() {
  const efforts = (models.efforts || []).filter((e) => Object.hasOwn(effortNames, e));
  render($('model-effort'), !mmFor && efforts.length ? html`
    <label class="model-effort" for="effort-picker">Reasoning effort
      <select class="select" id="effort-picker">
        <option value="default">Runner default</option>
        ${efforts.map((e) => html`<option value="${e}">${effortNames[e]}</option>`)}
      </select>
    </label>` : html``);
  const picker = $('effort-picker');
  if (picker) picker.value = efforts.includes(models.effort) ? models.effort : 'default';
  const opts = menuOptions();
  models.sel = Math.min(models.sel, Math.max(0, opts.length - 1));
  const cur = mmFor ? formModel(mmFor.form) : models.current;
  const opt = (o, i) => html`<button type="button" role="option" id="mopt-${i}" class="model-opt ${i === models.sel ? 'is-sel' : ''}" aria-selected="${o.id === cur ? 'true' : 'false'}" data-model="${o.id}">
    <span>${o.typed ? `Use “${o.id}”` : o.id}</span>${o.id === cur ? html`<sol-icon name="check"></sol-icon>` : !o.listed && !o.typed ? html`<em class="why">not listed</em>` : ''}</button>`;
  $('model-filter').setAttribute('aria-activedescendant', opts.length ? `mopt-${models.sel}` : '');
  if (!mmFor) {
    render($('model-list'), models.list === null
      ? html`<p class="why model-note">Asking your endpoint for its models…</p>`
      : html`<p class="why model-note">This chat · Current model: ${models.current || 'unavailable'}</p>
        ${models.error ? html`<p class="why model-note">${models.error}</p>` : ''}
        ${opts.slice(0, 200).map(opt)}
        ${!opts.length && !models.error ? html`<p class="why model-note">No matching models available.</p>` : ''}
        <button type="button" class="model-foot" data-model-settings>Endpoint and keys…</button>`);
    return;
  }
  const c = cats.state[mmFor.role] || { loading: true, models: [] };
  render($('model-list'), html`${c.loading ? html`<p class="why model-note" role="status">Asking ${hostOf(c.base)} for its models…</p>` : ''}
    ${!c.loading && c.error ? html`<p class="why model-note" role="alert">${catalogMessage(c)}</p>` : ''}
    ${!c.loading && !c.error && !c.models.length ? html`<p class="why model-note">${hostOf(c.base)} listed no models. Type a model's name to use it.</p>` : ''}
    ${opts.slice(0, 300).map(opt)}
    <div class="model-foot-row"><button type="button" class="model-foot" data-picker-refresh>Refresh</button>
      <button type="button" class="model-foot" data-picker-manual>Enter manually</button></div>`);
}

const hostOf = (u) => { try { return new URL(u).host || u; } catch { return u || 'the endpoint'; } };
function catalogMessage(c) {
  if (c.unsupported) return `${hostOf(c.base)} doesn't list its models. Enter the model's name by hand.`;
  if (c.auth) return `${hostOf(c.base)} refused the request: type this endpoint's API key above, then Refresh.`;
  return `Couldn't list the models: ${c.error}`;
}

async function pickModel(name) {
  $mm.hidden = true;
  if (mmFor) { setFormModel(mmFor.form, name); mmFor.anchor.focus(); mmFor = null; return; }
  if (models.session === state.cur && name) await chatCommand('model', name);
}

async function chatCommand(op, model = '') {
  const session = state.cur;
  if (!session || state.libChat) { toast('Open a runner chat first.'); return; }
  if (op === 'model' && !model) { await openModelMenu(); return; }
  if (state.sending) return;
  state.sending = true;
  try {
    const out = await call('raygent.chat_control', { session, op, model });
    if (state.cur !== session) return;
    if (op === 'model') {
      const row = info();
      if (row) row.model_override = out.current;
      renderHead();
    }
    toast(out.notice || `This chat uses ${out.current}`);
  } catch (e) { fail(e); } finally { state.sending = false; }
}
function closeModelMenu() { if ($mm.hidden) return; $mm.hidden = true; if (mmFor?.anchor?.isConnected) mmFor.anchor.focus(); else $text.focus(); mmFor = null; }

$('model-effort').addEventListener('change', async (e) => {
  const pick = e.target.closest('#effort-picker');
  if (!pick || mmFor || state.sending || models.session !== state.cur) return;
  const session = state.cur, model = models.current;
  pick.disabled = true;
  state.sending = true;
  try {
    const out = await call('raygent.chat_control', { session, op: 'effort', model: model + ' ' + pick.value });
    if (models.session !== session || state.cur !== session || models.current !== model || mmFor) return;
    models.effort = out.effort || '';
    models.efforts = out.efforts || [];
    toast(models.effort ? 'Reasoning effort: ' + effortNames[models.effort] : 'Using runner default effort');
  } catch (err) { fail(err); }
  finally {
    state.sending = false;
    pick.disabled = false;
    if (pick.isConnected) pick.value = models.effort || 'default';
  }
});
$('model-chip').addEventListener('click', (e) => { e.stopPropagation(); if ($mm.hidden || mmFor) openModelMenu(); else $mm.hidden = true; });
$('model-filter').addEventListener('input', () => { models.sel = 0; renderModels(); });
$('model-filter').addEventListener('keydown', (e) => {
  const opts = menuOptions();
  if (e.key === 'ArrowDown') { e.preventDefault(); models.sel = Math.min(opts.length - 1, models.sel + 1); renderModels(); $('mopt-' + models.sel)?.scrollIntoView({ block: 'nearest' }); }
  if (e.key === 'ArrowUp') { e.preventDefault(); models.sel = Math.max(0, models.sel - 1); renderModels(); $('mopt-' + models.sel)?.scrollIntoView({ block: 'nearest' }); }
  if (e.key === 'Enter') { e.preventDefault(); const o = opts[models.sel]; if (o) pickModel(o.id); }
  if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeModelMenu(); }
});
$('model-list').addEventListener('click', (e) => {
  if (e.target.closest('[data-model-settings]')) { $mm.hidden = true; openSettings(); return; }
  if (e.target.closest('[data-picker-refresh]')) { if (mmFor) refreshCatalog(mmFor.role, mmFor.form, true); return; }
  if (e.target.closest('[data-picker-manual]')) { if (mmFor) { const f = mmFor.form; $mm.hidden = true; mmFor = null; setManual(f, true); } return; }
  const b = e.target.closest('[data-model]');
  if (b) pickModel(b.dataset.model);
});
document.addEventListener('click', (e) => { if (!$mm.hidden && !e.target.closest('#model-menu') && !e.target.closest('#model-chip') && !e.target.closest('[data-picker]')) { $mm.hidden = true; mmFor = null; } }, true);
$who.addEventListener('click', (e) => { const b = e.target.closest('[data-menu-cur]'); if (b && state.cur) { e.stopPropagation(); showMenu(b, state.cur); } });

// ---------- composer ----------

function autosize() {
  $text.style.height = 'auto';
  $text.style.height = Math.min($text.scrollHeight, 240) + 'px';
}
$text.addEventListener('input', () => { autosize(); renderHead(); keepDraft(); });
$text.addEventListener('keydown', (e) => { if (sendsOnKey(e)) { e.preventDefault(); $('compose').requestSubmit(); } });

// Keyboard: Ctrl/Cmd+K search, Ctrl/Cmd+Shift+O new chat or task, Alt+Up/Down the previous or
// next chat in the list.
document.addEventListener('keydown', (e) => {
  const mod = e.ctrlKey || e.metaKey;
  if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    if (PHONE.matches) openDrawer(); else setSide('open');
    $('search').focus();
    $('search').select();
    return;
  }
  if (mod && e.shiftKey && e.key.toLowerCase() === 'o') { e.preventDefault(); startNew('chat'); $text.focus(); return; }
  if ((e.altKey && !mod) && (e.key === 'ArrowUp' || e.key === 'ArrowDown')) {
    const list = [...$sessions.querySelectorAll('.sess-open[data-id]')].map((x) => x.dataset.id);
    if (!list.length) return;
    e.preventDefault();
    const i = list.indexOf(state.cur);
    const next = e.key === 'ArrowUp' ? (i <= 0 ? list.length - 1 : i - 1) : (i < 0 || i >= list.length - 1 ? 0 : i + 1);
    open(list[next]);
  }
});

// Private selections originate only in this owner's composer or picker.
// No model, transcript, artifact, browser storage or HTML rendering of file text.
let selectionAbort, selectionRunner;
const picker = $('drive-picker');
function clearSelection() {
  selectionAbort?.abort();
  $('drive-path').value = '';
  $('drive-runner').textContent = '';
  $('drive-results').replaceChildren();
  $('drive-status').textContent = '';
}
picker.addEventListener('close', clearSelection);
window.addEventListener('pagehide', () => { clearSelection(); picker.close(); });
async function openDrive(folder = '', name = '', op = 'list') {
  clearSelection();
  selectionRunner = undefined;
  picker.show();
  $('drive-status').textContent = 'Checking runner…';
  const controller = selectionAbort = new AbortController();
  let st;
  try { st = await call('raygent.settings', {}); } catch {}
  if (controller.signal.aborted) return;
  if (!st || (!st.host && st.client_only)) {
    $('drive-status').textContent = 'Select a connected runner in Settings.';
    return;
  }
  selectionRunner = st.host || '';
  $('drive-runner').textContent = (st.host_name || 'This device') + ' · Private preview. File text stays out of Chat history and model requests.';
  browseDrive(folder, name, op);
}
async function browseDrive(folder, name = '', op = 'list', offset = 0) {
  selectionAbort?.abort();
  const controller = selectionAbort = new AbortController();
  const status = $('drive-status'), results = $('drive-results');
  const go = (label, run) => {
    const b = document.createElement('button');
    b.type = 'button'; b.className = 'mini'; b.textContent = label;
    b.addEventListener('click', run); results.append(b);
  };
  results.replaceChildren();
  $('drive-path').value = folder;
  status.textContent = op === 'count' ? 'Counting in an isolated offline container…' : 'Opening selection…';
  try {
    const res = await fetch('/api/drive-selection', {method:'POST', redirect:'error', cache:'no-store',
      signal:controller.signal, headers:{'Content-Type':'application/json','X-Raygent-Drive':'selection'},
      body:JSON.stringify({device:selectionRunner, folder, name, op, offset})});
    if (!res.ok) throw Error();
    const r = await res.json();
    if (controller.signal.aborted) return;
    if (r.problem) { status.textContent = r.problem; return; }
    if (name) {
      status.textContent = name + (op === 'count' ? ' · Offline container' : ' · Local text');
      go('Back to folder', () => browseDrive(folder));
      if (op !== 'read') go('Read text', () => browseDrive(folder,name,'read'));
      if (op !== 'summary') go('Opening points', () => browseDrive(folder,name,'summary'));
      if (op !== 'count') go('Count offline', () => browseDrive(folder,name,'count'));
      const pre = document.createElement('pre');
      pre.textContent = r.text || 'Empty file'; results.append(pre);
      return;
    }
    status.textContent = r.entries?.length ? 'Select a folder or text file (up to 64 KiB).' : 'No visible entries.';
    if (folder) go('↑ Parent folder', () => browseDrive(folder.split('/').slice(0,-1).join('/')));
    if (offset) go('First page', () => browseDrive(folder));
    for (const entry of r.entries || []) {
      const dir = entry.type === 'dir';
      go(entry.name + (dir ? ' /' : ' · ' + entry.size + ' B'), () => dir
        ? browseDrive([folder,entry.name].filter(Boolean).join('/'))
        : browseDrive(folder,entry.name,'read'));
    }
    if (r.next) go('Next page', () => browseDrive(folder,'','list',r.next));
  } catch {
    if (!controller.signal.aborted) status.textContent = 'Check Sol and update Raygent on the selected runner.';
  }
}
$('drive-form').addEventListener('submit', e => {
  e.preventDefault();
  if (selectionRunner !== undefined) browseDrive($('drive-path').value.trim().replace(/^SolDrive\//i,'').replace(/\/$/,''));
});
function drivePrompt(text) {
  const match = /^(what['’]s in|what is in|list|read|summari[sz]e)\s+(?:my\s+)?SolDrive(?:\/(.*?))?\??$/i.exec(text);
  if (!match) return false;
  const parts = (match[2] || '').replace(/\/$/,'').split('/');
  const file = /^(read|summari)/i.test(match[1]) ? parts.pop() : '';
  openDrive(parts.join('/'), file, !file ? 'list' : /^read/i.test(match[1]) ? 'read' : 'summary');
  return true;
}

$('compose').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (dictating.active || (!$text.value.trim() && !state.files.length)) return;
  if (state.sending) return;
  const command = /^\/(model|compress)(?:\s+([\s\S]*))?$/.exec($text.value.trim());
  if (command) {
    const [, op, name = ''] = command;
    if (state.files.length || (op === 'compress' && name) || /\s/.test(name)) {
      toast('Use /model [name] or /compress on its own, without attachments.'); return;
    }
    $text.value = ''; clearDraft(); autosize();
    await chatCommand(op, name);
    return;
  }
  if (!state.files.length && curMode() === 'chat' && drivePrompt($text.value.trim())) { $text.value = ''; clearDraft(); autosize(); return; }
  const text = withFiles($text.value.trim() || 'Have a look at the attached file.');
  state.sending = true;
  const submitted = state.cur, draft = $text.value;
  const key = composerKey(), generation = state.gen, files = state.files.slice();
  const sameComposer = () => generation === state.gen && key === composerKey();
  const unchanged = () => draft === $text.value && files.length === state.files.length &&
    files.every((file, i) => file === state.files[i]);
  const feedback = document.createElement('div');
  feedback.className = 'quiet-line';
  feedback.setAttribute('role','status');
  if (submitted && state.tl.running) {
    feedback.textContent = 'Sending…';
    $('compose').prepend(feedback);
  }
  try {
    if (voice.on && !voice.waiting && !state.tl.running && ['listening','muted','speaking','transcribing'].includes(voice.phase)) {
      if (await said(text)) {
        if (submitted !== state.cur || draft === $text.value) { $text.value = ''; clearDraft(); }
      }
    } else if (!state.cur || state.libChat) {
      // A library-only chat continues as a new chat on the selected runner (no replay: the
      // earlier messages go in as quoted context).
      const prompt = state.libChat ? libraryPrompt(state.libChat.messages, text) : text;
      const out = await startTypedTask(newTask(prompt));
      if (out.info && !state.sessions.some((x) => x.id === out.info.id)) state.sessions.unshift(out.info);
      // A slow start can finish after edits or after switching conversations.
      if (!sameComposer()) { renderSessions(); return; }
      if (unchanged()) { $text.value = ''; clearDraft(); }
      open(out.session);
    } else {
      await sendFollowUp(state.cur, text);
      if (!sameComposer() || !unchanged()) return;
      $text.value = '';
      clearDraft();
    }
    autosize();
    renderHead();
  } catch (err) { fail(new Error('Send not confirmed. Check the chat before retrying. ' + err.message)); } finally { feedback.remove(); state.sending = false; }
});

// Preserve one admission ID across ambiguous network errors and reloads.
// No extra copy of the prompt or attachment is written to browser storage.
const pendingSend = new Map();
const requestID = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('');
function startTypedTask(task) {
  return admitSend('start', JSON.stringify(task), id => call('raygent.start', {...task, request_id:id}));
}
function sendFollowUp(session, text) {
  return admitSend(session, text, id => call('raygent.prompt', { session, text, request_id:id }));
}
async function admitSend(session, text, send) {
  const key = 'raygent.send.' + session;
  let saved = pendingSend.get(session);
  let digest = '';
  if (crypto.subtle) {
    const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
    digest = Array.from(new Uint8Array(bytes), n => n.toString(16).padStart(2, '0')).join('');
    try { saved ||= JSON.parse(sessionStorage.getItem(key)); } catch {}
  }
  const id = saved && (digest ? saved.digest === digest : saved.text === text)
    ? saved.id : requestID();
  pendingSend.set(session, { id, digest, text: digest ? '' : text });
  if (digest) try { sessionStorage.setItem(key, JSON.stringify({ id, digest })); } catch {}
  try {
    const result = await send(id);
    clearPendingSend(session);
    return result;
  } catch (err) {
    if (!err?.message?.includes('delivery unconfirmed after interruption')) throw err;
    clearPendingSend(session);
    throw err;
  }
}
function clearPendingSend(session) {
  pendingSend.delete(session);
  try { sessionStorage.removeItem('raygent.send.' + session); } catch {}
}

// ---------- status ----------

async function loadStatus() {
  try { state.status = await call('raygent.status', {}); } catch (e) { fail(e); return null; }
  const s = state.status;
  const notes = [];
  if (s.note) notes.push(html`<p class="note">${s.note}${s.model_configured ? '' : html` <button type="button" class="linkish" data-open-setup>${s.remote ? 'Check runner' : 'Set up a model'}</button>`}</p>`);
  if (!s.model_configured && !s.note) notes.push(html`<p class="note">No model is set up, so tasks can't run. Add <code>[models.main]</code> to the agent's config.toml and its key to secrets.toml.</p>`);
  render($notes, html`${notes}`);
  return s;
}

// ---------- settings ----------

$('runner-chip').addEventListener('click', async () => {
  await openSettings();
  $('settings-body').querySelector('[data-host]')?.focus();
});
function showStatus() { openSettings(); }

async function openSettings() {
  if (live) endCall();
  dictating.discard();
  closeDrawer(false);
  closeCanvas();
  $('chat').hidden = true;
  $('settings').hidden = false;
  await Promise.all([loadStatus(), loadSettings(false)]);
  renderSettings();
}

function closeSettings() {
  const key = $('settings-body').querySelector('[data-runner-model] [name=key]');
  if (key) key.value = '';
  $('settings').hidden = true;
  $('chat').hidden = false;
  seeSchedule();
}

// iconDataURL turns a chosen image into a square PNG data URL, cropped to the centre and
// scaled to 128 px (96 px if that is still too big for the core's 48 KB cap).
async function iconDataURL(file) {
  if (file.size > 20 << 20) throw new Error('Choose a picture under 20 MB.');
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = url;
    await img.decode().catch(() => { throw new Error('That file is not a picture this browser can read.'); });
    const side = Math.min(img.naturalWidth, img.naturalHeight);
    if (!side) throw new Error('That picture is empty.');
    for (const size of [128, 96, 64]) {
      const c = document.createElement('canvas');
      c.width = c.height = size;
      c.getContext('2d').drawImage(img, (img.naturalWidth - side) / 2, (img.naturalHeight - side) / 2, side, side, 0, 0, size, size);
      const out = c.toDataURL('image/png');
      if (out.length * 3 / 4 < 46 << 10) return out;
    }
    throw new Error('That picture is too detailed to keep small. Try a simpler one.');
  } finally { URL.revokeObjectURL(url); }
}

// showAgentIcon puts the agent's picture in the tab (favicon) and the call view.
function showAgentIcon() {
  const src = agentIcon(state.settings);
  const link = document.querySelector('link[rel="icon"]');
  if (link && link.getAttribute('href') !== src) link.setAttribute('href', src);
  const face = $('call-face');
  if (face && face.getAttribute('src') !== src) face.setAttribute('src', src);
}

async function loadSettings(show = true) {
  const [settings] = await Promise.all([call('raygent.settings', {}).catch(() => null), loadGrants()]);
  state.settings = settings;
  showAgentIcon();
  if (state.settings?.client_only || state.settings?.host) state.gpt = null;
  else await loadGPT();
  renderHead();
  if (!show) return;
  renderSettings();
}

const PROVIDERS = [
  ['OpenAI', 'https://api.openai.com/v1'],
  ['OpenRouter', 'https://openrouter.ai/api/v1'],
  ['Groq', 'https://api.groq.com/openai/v1'],
  ['DeepSeek', 'https://api.deepseek.com/v1'],
  ['Mistral', 'https://api.mistral.ai/v1'],
  ['Ollama (this machine)', 'http://127.0.0.1:11434/v1'],
  ['LM Studio (this machine)', 'http://127.0.0.1:1234/v1'],
];

function protocolFields(m, remote = false) {
  const choices = (values, selected) => values.map(([value, label]) =>
    html`<option value="${value}" ${selected === value ? raw('selected') : ''}>${label}</option>`);
  const keep = remote ? [['', 'Keep saved or use default']] : [];
  return html`<label>API protocol<select name="api" class="select">
    ${choices([...keep, ['auto', 'Automatic'], ['responses', 'Responses'], ['chat', 'Chat Completions']], remote ? '' : m?.api || 'auto')}
  </select></label>
  <label>Reasoning effort<select name="reasoning_effort" class="select">
    ${choices([...keep, ['default', 'Model default'], ...['none','minimal','low','medium','high','xhigh'].map(v => [v, v])], remote ? '' : m?.reasoning_effort || 'default')}
  </select></label>
  <p class="why">Automatic uses Responses for known OpenAI reasoning models on api.openai.com/v1 and Chat Completions elsewhere. Choose Model default if unsure which efforts the model supports.</p>`;
}

function protocolValues(data) {
  return {api: data.get('api') || undefined, reasoning_effort: data.get('reasoning_effort') || undefined};
}

function resetProtocol(f) {
  f.elements.namedItem('api').selectedIndex = 0;
  f.elements.namedItem('reasoning_effort').selectedIndex = 0;
}

// A model form: provider, endpoint, a searchable model picker that lists what THIS form's
// endpoint advertises (raygent.models with base_url), and the key. Cheap can use the main model.
function modelForm(role, m) {
  const main = role === 'main';
  const url = m?.base_url || (main ? 'https://api.openai.com/v1' : '');
  const known = PROVIDERS.find((p) => p[1] === url);
  const model = m?.model || '';
  return html`<form class="setup" data-role="${role}" data-saved-base="${m?.base_url || ''}" data-saved-model="${model}" autocomplete="off">
    <label>Provider<select name="provider" class="select" data-provider>
      ${!main ? html`<option value="" ${!url ? raw('selected') : ''}>Same as the main model</option>` : ''}
      ${PROVIDERS.map(([n, u]) => html`<option value="${u}" ${u === url ? raw('selected') : ''}>${n}</option>`)}
      <option value="custom" ${url && !known ? raw('selected') : ''}>Other (OpenAI-compatible)</option>
    </select></label>
    <label class="ep-row">Endpoint<input name="base_url" type="url" ${main ? raw('required') : ''} value="${url}" data-endpoint></label>
    <div class="pick-field">
      <span class="pick-label" id="pick-${role}-label">Model</span>
      <div class="pick-row">
        <button type="button" class="select picker" data-picker="${role}" aria-haspopup="listbox" aria-labelledby="pick-${role}-label pick-${role}-value"><span id="pick-${role}-value" class="picker-value"></span></button>
        <button type="button" class="icon-btn quiet" data-refresh="${role}" aria-label="Refresh the model list" title="Refresh the model list"><sol-icon name="refresh"></sol-icon></button>
      </div>
      <input name="model" class="manual" aria-labelledby="pick-${role}-label" placeholder="The model's exact name" value="${model}" hidden spellcheck="false">
      <p class="why pick-status" role="status" data-status="${role}"></p>
    </div>
    ${protocolFields(m)}
    <label class="key-row">API key<input name="key" type="password" data-key placeholder="${m ? 'Leave empty to keep the current key' : main ? 'sk-…' : 'Empty: use the main key'}"></label>
    ${(m?.solcrypt ?? m?.raypass) ? html`<p class="why">The key is in SolCrypt, so every device uses it.</p>` : ''}
    <label class="check"><input type="checkbox" name="solcrypt" ${(m?.solcrypt ?? m?.raypass) || (!m && state.settings?.soldrive) ? raw('checked') : ''}>
      <span>Keep the key in SolCrypt: encrypted, and on all your devices</span></label>
    <div class="row-actions"><button type="submit" class="save">Save${main ? ' and restart the agent' : ''}</button>
    ${!main && m ? html`<button type="button" class="mini" data-drop-cheap>Use the main model</button>` : ''}</div>
  </form>`;
}

// ---------- the settings model pickers ----------

const cats = new Catalogs((args) => call('raygent.models', args));
const manual = {}; // role → typing the model by hand
const formOf = (role) => $('settings-body').querySelector(`form.setup[data-role="${role}"]`);
const formModel = (f) => f.querySelector('[name=model]').value.trim();
const formBase = (f) => normBase(f.querySelector('[name=base_url]').value);
const usesMain = (f) => f.dataset.role === 'cheap' && f.querySelector('[data-provider]').value === '';

function setFormModel(f, name) {
  f.querySelector('[name=model]').value = name;
  updatePicker(f);
}
function setManual(f, on) {
  manual[f.dataset.role] = on;
  updatePicker(f);
  if (on) f.querySelector('[name=model]').focus();
}

// updatePicker shows the form's model and the state of its endpoint's list, in place (a
// re-render would lose what was typed into the form).
function updatePicker(f) {
  if (!f) return;
  const role = f.dataset.role, c = cats.state[role], model = formModel(f), same = usesMain(f);
  const man = !!manual[role] && !same;
  const btn = f.querySelector('[data-picker]'), input = f.querySelector('[name=model]');
  btn.hidden = man;
  input.hidden = !man;
  btn.disabled = same;
  f.querySelector('[data-refresh]').disabled = same;
  f.querySelector('.ep-row').hidden = same;
  f.querySelector('.key-row').hidden = same;
  f.querySelector('label.check').hidden = same;
  if (same) input.value = '';
  f.querySelector('.picker-value').textContent = same ? 'The main model' : model || 'Choose a model';
  btn.classList.toggle('is-empty', !model && !same);
  let status = '';
  if (same) status = 'Cheap work uses the main model and its key.';
  else if (man) status = 'Typing the name by hand.';
  else if (!c || c.loading) status = c ? `Asking ${hostOf(c.base)} for its models…` : '';
  else if (c.error) status = catalogMessage(c);
  else if (!c.models.length) status = `${hostOf(c.base)} listed no models.`;
  else if (model && !c.models.includes(model)) status = `${hostOf(c.base)} doesn't list ${model}; it is kept as chosen.`;
  else status = `${c.models.length} model${c.models.length === 1 ? '' : 's'} from ${hostOf(c.base)}.`;
  const st = f.querySelector('[data-status]');
  st.textContent = status;
  st.innerHTML += man ? ' <button type="button" class="linkish" data-picker-list>Choose from the list</button>' : '';
  if (!$mm.hidden && mmFor?.role === role) renderModels();
}

// refreshCatalog lists the models of the form's endpoint now. Only the key typed into this
// form goes with it; otherwise the server uses a saved key only for its own saved endpoint.
async function refreshCatalog(role, f = formOf(role), force = false) {
  if (!f || usesMain(f)) { updatePicker(f); return; }
  const base = formBase(f);
  if (!/^https?:\/\/./.test(base)) { cats.select(role, base); updatePicker(f); return; }
  if (!force && cats.state[role]?.base === base && !cats.state[role].error) { updatePicker(f); return; }
  const key = f.querySelector('[name=key]').value.trim();
  const p = cats.load(role, base, key);
  updatePicker(f);
  if (await p) updatePicker(formOf(role));
}

function openPicker(f, anchor) {
  mmFor = { role: f.dataset.role, form: f, anchor };
  $('model-filter').value = '';
  models.sel = 0;
  renderModels();
  placeModelMenu(anchor, false);
  $('model-filter').focus();
  refreshCatalog(f.dataset.role, f);
}

let endpointTimer = 0;
$('settings-body').addEventListener('input', (e) => {
  if (e.target.name === 'base_url' && e.target.form?.elements.namedItem('api')) resetProtocol(e.target.form);
  if (e.target.name === 'base_url' && e.target.form?.hasAttribute('data-runner-model'))
    e.target.form.elements.namedItem('key').value = '';
  const f = e.target.closest('form.setup');
  if (!f) return;
  if (e.target.matches('[data-endpoint]')) {
    // A key typed for the earlier endpoint is not sent to this one.
    const k = f.querySelector('[name=key]');
    if (k.value && normBase(e.target.value) !== (f.dataset.keyFor || '')) k.value = '';
    cats.select(f.dataset.role, formBase(f));
    updatePicker(f);
    clearTimeout(endpointTimer);
    endpointTimer = setTimeout(() => refreshCatalog(f.dataset.role, f), 600);
  }
  if (e.target.matches('[data-key]')) f.dataset.keyFor = formBase(f);
  if (e.target.matches('[name=model]')) updatePicker(f);
});
$('settings-body').addEventListener('click', (e) => {
  const pk = e.target.closest('[data-picker]');
  if (pk) {
    e.stopPropagation();
    const f = pk.closest('form');
    if (!$mm.hidden && mmFor?.form === f) { closeModelMenu(); return; }
    openPicker(f, pk);
    return;
  }
  const rf = e.target.closest('[data-refresh]');
  if (rf) { refreshCatalog(rf.dataset.refresh, rf.closest('form'), true); return; }
  if (e.target.closest('[data-picker-list]')) { const f = e.target.closest('form'); setManual(f, false); openPicker(f, f.querySelector('[data-picker]')); }
}, true);
$('settings-body').addEventListener('keydown', (e) => {
  const pk = e.target.closest('[data-picker]');
  if (pk && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) { e.preventDefault(); openPicker(pk.closest('form'), pk); }
});

// ---------- Sign in with ChatGPT (optional; API keys are set up in Model above) ----------

// state.gpt: the sign-in as raygent.chatgpt reports it; null hides the section (not built
// here), {error} says why it can't be used on this device.
async function loadGPT() {
  try { state.gpt = await call('raygent.chatgpt', {}); }
  catch (e) { state.gpt = e && e.code === 'not_implemented' ? null : { error: e.message || String(e) }; }
}

function gptSection() {
  const g = state.gpt;
  if (!g) return '';
  const when = (t) => t ? new Date(t).toLocaleString() : '';
  const inUse = (g.roles || []).length
    ? `In use for the ${g.roles.map((r) => r === 'main' ? 'main' : 'cheap').join(' and ')} model.`
    : 'Not in use yet: the models above still use their own endpoints.';
  let body;
  if (g.error) {
    body = html`<p class="why gpt-error" role="alert">${g.error}</p>`;
  } else if (g.pending) {
    body = html`<p class="why" data-gpt-state="pending">Waiting for you to finish signing in in the browser.</p>
      <div class="row-actions"><a class="mini" href="${g.url}" target="_blank" rel="noopener noreferrer">Open the sign-in page again</a></div>`;
  } else if (!g.signed_in) {
    body = html`<p class="why" data-gpt-state="out">Not signed in.</p>
      <div class="row-actions"><button type="button" class="save" data-gpt="login">Sign in with ChatGPT</button></div>`;
  } else {
    body = html`<p class="why" data-gpt-state="in">Signed in as <strong>${g.email || g.account || 'your ChatGPT account'}</strong>.
        ${g.plan_usage ? 'Plan usage granted.' : 'Plan usage was NOT granted: sign out and sign in again, and allow it.'} ${inUse}</p>
      <form class="explain" data-gpt-use><input name="model" aria-label="Model your plan offers" placeholder="Model your plan offers, e.g. gpt-5" value="${(g.roles || []).includes('main') ? (state.settings?.main?.model || '') : ''}" required>
        <button type="submit" class="mini mini-go">Use for the main model</button></form>
      <div class="row-actions"><button type="button" class="mini" data-gpt="logout">Sign out</button></div>`;
  }
  return html`<section class="sec" id="gpt-sec"><h2>Sign in with ChatGPT</h2>
    <p class="why">Optional: your ChatGPT plan pays for Raygent's model calls instead of an API key. If the plan refuses a call (a usage limit, say), the call fails and says why; Raygent never falls back to an API key, a paid API or another model. Tokens stay on this device.</p>
    ${body}
    ${g.login_error ? html`<p class="why gpt-error" role="alert" data-gpt-error="login">Sign-in failed: ${g.login_error}</p>` : ''}
    ${g.last_error ? html`<p class="why gpt-error" role="alert" data-gpt-error="plan">Last ChatGPT problem (${when(g.last_error_at)}): ${g.last_error}</p>` : ''}
  </section>`;
}

// gptFollow waits for a browser sign-in to finish (each call returns within two minutes).
async function gptFollow() {
  for (let i = 0; i < 6 && state.gpt && state.gpt.pending; i++) {
    try { state.gpt = await call('raygent.chatgpt_wait', {}); } catch (e) { state.gpt = { error: e.message || String(e) }; }
    if (!$('settings').hidden) renderSettings();
  }
  if (state.gpt?.signed_in) { toast('Signed in with ChatGPT.'); await loadStatus(); }
}

const appearances = { auto: 'Monochrome · system', light: 'Monochrome · light', dark: 'Monochrome · dark', sol: 'Follow Sol' };
function setAppearance(choice) {
  const current = Object.hasOwn(appearances, choice) ? choice : 'auto';
  document.documentElement.dataset.appearance = current;
  try { localStorage.setItem('raygent.appearance', current); } catch {}
}
try { setAppearance(localStorage.getItem('raygent.appearance')); } catch { setAppearance('auto'); }
// Standalone Android uses native safe bounds. Its bar background follows
// the active page appearance even when it differs from the system theme.
if (globalThis.RaygentAndroid?.refreshSystemBars) {
  const refresh = () => RaygentAndroid.refreshSystemBars();
  new MutationObserver(refresh).observe(document.documentElement, {
    attributes:true, attributeFilter:['data-appearance','data-theme'],
  });
  matchMedia('(prefers-color-scheme: dark)').addEventListener('change', refresh);
}
function appearancePanel() {
  return html`<section class="sec"><h2>Appearance</h2>
    <label>This device <select class="select" data-appearance-choice>
      ${Object.entries(appearances).map(([key, name]) => html`<option value="${key}" ${document.documentElement.dataset.appearance === key ? raw('selected') : ''}>${name}</option>`)}
    </select></label>
    <p class="why">Follow Sol matches the theme in Sol Home.</p>
  </section>`;
}

// Only the authenticated Settings route sees account status. Never put a
// credential, authorization URL or issuer into the generic action channel.
function planPanel(panel, info) {
  const device = panel.dataset.runnerPlan;
  const name = state.settings.devices.find(d => d.id === device)?.name;
  const current = info.provider === 'chatgpt' ? 'ChatGPT plan' : info.provider === 'api' ? 'API endpoint' : 'Unconfigured';
  const store = { cli: 'CLI config for the same OS user', sol: 'Sol app config', runner: 'runner config' }[info.store];
  const problem = {
    'signed-out': 'No sign-in in this runner’s active configuration. Sign in on the runner as the service user with raygent chatgpt login. Check SOL_APP_DATA/config and the CLI config directory. The official browser callback returns to the signing-in computer’s loopback address.',
    scope: 'This sign-in lacks ChatGPT plan access. Authorize the plan on the runner.',
    unavailable: 'Could not verify this account’s models. Check connectivity and sign-in on the runner.',
    empty: 'This account lists no available plan models.',
    restored: 'Previous Main configuration restored. Refresh to check the plan.',
  }[info.status];
  const choices = info.models || [];
  render(panel, html`
    <p class="why"><strong>Main on ${name}</strong> · ${current} ${info.main} ${['runner','plan'].includes(info.source) ? '· runner override' : ''}</p>
    ${store ? html`<p class="why">Sign-in store · ${store}</p>` : ''}
    ${info.email ? html`<p class="why">ChatGPT account · ${info.email}</p>` : ''}
    ${problem ? html`<p class="why">${problem}</p>` : ''}
    ${info.status === 'ready' && choices.length ? html`
      <label>ChatGPT plan model<select class="select" data-plan-choice>
        ${choices.map(m => html`<option value="${m.slug}" ${info.provider === 'chatgpt' && info.main === m.slug ? raw('selected') : ''}>${m.display_name || m.slug}</option>`)}
      </select></label>
      <p class="why">Changes Main only and restarts the agent on ${name}. Cheap keeps its settings. No API fallback.</p>
      <button type="button" class="save" data-plan-op="use">Use ChatGPT for Main on ${name}</button>` : ''}
    ${info.restore ? html`<button type="button" class="mini" data-plan-op="restore">Restore previous Main on ${name}</button>` : ''}
    <button type="button" class="mini" data-plan-op="status">Refresh plan status</button>
    <p class="why" role="status"></p>`);
  panel.dataset.account = info.account || '';
}

async function runnerPlan(panel, op) {
  const device = panel.dataset.runnerPlan;
  const chooser = $('settings-body').querySelector('[data-host]');
  const status = panel.querySelector('[role=status]');
  if (panel.dataset.busy || !chooser || chooser.disabled) return;
  const selected = () => panel.isConnected && state.settings.host === device &&
    chooser.value === (state.settings.host_auto ? '' : device);
  if (!selected()) { status.textContent = 'Runner changed. Reopen Settings.'; return; }
  const request = { device, op };
  if (op === 'use') {
    request.model = panel.querySelector('[data-plan-choice]').value;
    request.account = panel.dataset.account;
  }
  panel.dataset.busy = '1';
  chooser.disabled = true;
  for (const b of panel.querySelectorAll('button,select')) b.disabled = true;
  status.textContent = op === 'status' ? 'Checking the selected runner…' : 'Updating Main on the runner…';
  try {
    const response = await fetch('/api/runner-plan', {method:'POST', redirect:'error', headers:{
      'Content-Type':'application/json', 'X-Raygent-Settings':'model'}, body:JSON.stringify(request)});
    if (!response.ok) throw new Error();
    const info = await response.json();
    if (!selected() || info.device !== device) throw new Error();
    planPanel(panel, info);
    if (op !== 'status') {
      toast(op === 'use' ? 'Main now uses ChatGPT on this runner.' : 'Previous Main restored.');
      await loadStatus();
    }
  } catch {
    if (panel.isConnected) render(panel, html`
      <p class="why" role="status">Could not confirm the runner’s configuration. Check Sol manager permission, pairing, runner version and account availability.</p>
      <button type="button" class="mini" data-plan-op="status">Refresh plan status</button>`);
  } finally {
    delete panel.dataset.busy;
    chooser.disabled = false;
  }
}

$('settings-body').addEventListener('toggle', e => {
  const panel = e.target.querySelector?.('[data-runner-plan]');
  if (e.target.matches?.('.runner-setup') && e.target.open && panel) runnerPlan(panel, 'status');
}, true);
$('settings-body').addEventListener('click', e => {
  const b = e.target.closest('[data-plan-op]');
  if (b) runnerPlan(b.closest('[data-runner-plan]'), b.dataset.planOp);
});

// Remote keys must never reach the local catalog picker or an action.
function runnerSetup(host) {
  if (host?.state !== 'ready') return '';
  if (!host.configure_model) return html`<p class="why">Update Raygent on ${host.name} to configure its model here.</p>`;
  return html`<details class="runner-setup">
    <summary>Configure model on ${host.name}</summary>
    ${host.configure_plan ? html`<div data-runner-plan="${host.id}">
      <button class="mini" type="button" data-plan-op="status">Check ChatGPT plan</button>
      <p class="why" role="status"></p></div>`
      : html`<p class="why">Update Raygent on ${host.name} for ChatGPT plan controls.</p>`}
    <form method="post" autocomplete="off" data-runner-model="${host.id}">
      <p class="why">Use an OpenAI-compatible endpoint. The key stays on ${host.name}. Saving restarts its agent.</p>
      <label>Endpoint<input name="base_url" type="url" required placeholder="https://api.openai.com/v1" spellcheck="false" autocapitalize="none"></label>
      <label>Model<input name="model" required placeholder="Exact model name" spellcheck="false" autocapitalize="none"></label>
      ${protocolFields(null, true)}
      <label>Credential<select name="credential" class="select">
        <option value="new">Save a new key</option>
        ${host.model_configured ? html`<option value="reuse">Reuse saved key at this exact endpoint</option>` : ''}
        <option value="none">Endpoint needs no key</option>
      </select></label>
      <label>API key<input name="key" type="password" autocomplete="new-password" placeholder="Enter a new or replacement key" required></label>
      <p class="why">Reuse keeps the runner’s current key, including a linked SolCrypt key if unlocked. ChatGPT sign-in stays separate.</p>
      <div class="row-actions"><button class="save" type="submit">Save on ${host.name}</button></div>
      <p role="status" class="why"></p>
    </form>
  </details>`;
}

function runnerPanel(st, status) {
  const remote = st.host || st.client_only;
  const devices = st.devices || [];
  const host = devices.find(d => d.id === st.host);
  const name = host?.name || st.host_name || (st.client_only ? 'No runner selected' : 'This device');
  let detail = status.model_configured ? status.model : 'Set up a model below.';
  if (remote) {
    if (!st.sol) detail = 'Connect to Sol to find a computer.';
    else if (!host) detail = st.host ? 'Runner unavailable. Check pairing in Sol.' : status.note || 'Choose a paired computer below.';
    else if (host.state === 'ready') detail = host.model_configured
      ? 'Model configured. Provider credentials stay on the runner.'
      : 'Set up a model on ' + name + ' to start a chat.';
    else detail = runnerLabel(host);
  }
  return html`<section class="sec runner-panel">
    <h2>Run tasks on</h2>
    <div class="runner-current"><strong>${name}</strong>
      ${host?.anchor ? html`<span>Sol Anchor</span>` : ''}
      ${st.host_auto ? html`<span>Automatic</span>` : ''}</div>
    <p class="why" role="status">${detail}</p>
    ${st.sol ? html`<select class="select" data-host aria-label="Run tasks on">
      <option value="" ${(!st.host && !st.local_runner) || st.host_auto ? raw('selected') : ''}>Choose automatically</option>
      ${!st.client_only ? html`<option value="local" ${st.local_runner ? raw('selected') : ''}>This device</option>` : ''}
      ${st.host && !st.host_auto && !host ? html`<option selected disabled value="${st.host}">${name} (unavailable)</option>` : ''}
      ${devices.map(d => html`<option value="${d.id}" data-name="${d.name}" ${d.id === st.host && !st.host_auto ? raw('selected') : ''}>${d.anchor ? 'Anchor · ' : ''}${runnerLabel(d)}</option>`)}
    </select>` : ''}
    ${st.sol ? runnerSetup(host) : ''}
    ${host && !st.host_auto && globalThis.RaygentAndroid?.checkVoiceControl ? html`<button class="mini" type="button" data-check-voice-control>Check phone voice control</button>` : ''}
    ${st.client_only && st.sol && (!st.host || st.host_auto) ? html`<button class="mini" type="button" data-discover>Find runners again</button>` : ''}
  </section>`;
}

function renderSettings() {
  const s = state.status || {}, st = state.settings;
  const sb = s.sandbox || {};
  if (!st) {
    render($('settings-body'), html`${appearancePanel()}<p class="why">Settings unavailable. Reopen Settings to try again.</p>`);
    afterSettingsRender();
    return;
  }
  st.rules ??= [];
  const sel = state.ruleSel && st.rules.find((r) => r.name === state.ruleSel) ? state.ruleSel : (st.rules[0]?.name || '');
  const rf = st.rules.find((r) => r.name === sel);
  render($('settings-body'), html`
    ${runnerPanel(st, s)}
    ${st.sol && (!st.client_only || st.host) ? html`<section class="sec" data-jobs></section>` : ""}
    ${st.sol && (!st.client_only || st.host) ? html`<section class="sec" data-daily>Checking daily planning…</section>` : ""}
    <section class="sec">
      <h2>Voice calls</h2>
      <select class="select" data-call-provider aria-label="Voice call provider">
        <option value="local">Local · Whisper and selected voice</option>
        <option value="live">OpenAI · GPT-Live 1.2</option>
      </select>
      <p class="why">Live sends audio to OpenAI using the selected runner’s main OpenAI API key. $0.05/min, 15 seconds billed at setup, five-minute timer. Backend work costs extra. Foreground only.</p>
      <details id="live-history" hidden><summary>Last Live transcript on this page</summary><pre class="item-body"></pre></details>
      <h2>Speaking voice</h2>
      <select class="select" data-speech aria-label="Speaking voice">
        <option value="piper">Piper · default</option>
        <option value="kokoro" disabled>Kokoro · English</option>
      </select>
      <p class="why" data-speech-note role="status">Checking the selected runner…</p>
      <div class="row-actions" data-kokoro-actions></div>
    </section>
    ${chatToolsPanel()}
    ${appearancePanel()}
    ${globalThis.RaygentAndroid ? html`<section class="sec"><h2>Sol on this phone</h2>
      ${RaygentAndroid.solConnected() && RaygentAndroid.solNeedsReconnect && RaygentAndroid.solNeedsReconnect()
        ? html`<p class="why">Connected, but Sol has not allowed Raygent to reach your other devices yet, so chats and tasks on your computers can't be opened from this phone. Reconnect and allow it.</p>
          <div class="row-actions"><button type="button" class="save" data-sol="on">Reconnect to Sol</button><button type="button" class="mini" data-sol="off">Disconnect</button></div>`
        : RaygentAndroid.solConnected()
        ? html`<p class="why">Connected. Raygent can find your paired computers.</p>
          <div class="row-actions"><button type="button" class="mini" data-sol="off">Disconnect</button></div>`
        : html`<p class="why">Connect to Sol to find your computers and use their configured models.</p>
          <div class="row-actions"><button type="button" class="save" data-sol="on">Connect to Sol</button></div>`}
    </section>` : ''}
    <section class="sec"><h2>Agent</h2>
      <p class="why">Shown in chats, calls and the browser tab.</p>
      <div class="agent-face-row"><img class="agent-face" src="${agentIcon(st)}" alt="The agent's picture">
        <label class="mini">Choose picture<input id="agent-icon-file" type="file" accept="image/png,image/jpeg,image/webp,image/gif" hidden></label>
        ${st.agent_icon ? html`<button id="agent-icon-clear" class="mini" type="button">Use Raygent's mark</button>` : ''}</div>
      <form id="agent-name" class="explain"><input name="name" maxlength="40" placeholder="Raygent" value="${st.agent_name || ''}" aria-label="Agent name"><button type="submit" class="mini mini-go">Save</button></form>
    </section>
    ${st.client_only || st.host ? '' : html`<section class="sec"><h2>Model</h2>
      <p class="why">Any OpenAI-compatible endpoint: OpenAI is <code>https://api.openai.com/v1</code>, OpenRouter <code>https://openrouter.ai/api/v1</code>. Keys stay on this device.</p>
      ${modelForm('main', st.main)}
      <h3>Cheap model</h3>
      <p class="why">Used for learning memory and skills and for summaries. Optional.</p>
      ${modelForm('cheap', st.cheap)}
    </section>

    ${gptSection()}`}

    ${st.sol && !st.client_only ? html`<section class="sec"><h2>Task notifications</h2>
      <label>Send notices from this host
      <select class="select" data-notices>
        <option value="off" ${!st.notify ? raw('selected') : ''}>Off</option>
        <option value="" ${st.notify && !st.notify_device ? raw('selected') : ''}>This device</option>
        ${(st.devices || []).map((d) => html`<option value="${d.id}" ${st.notify && st.notify_device === d.id ? raw('selected') : ''}>${d.name || d.id}</option>`)}
      </select></label>
      <p class="why">Remote notices need both devices online and notifications allowed in Sol on the receiving device. No offline queue. Tap a notice to open the chat.</p>
    </section>` : ''}
    ${st.client_only || st.host ? '' : html`<section class="sec"><h2>Coder and approvals</h2>
      <p class="why">Each Coder task mounts only your project at /work. New tasks include curl and outbound internet unless the runner explicitly disables it. Existing offline tasks keep their packages and stay offline. For internet, start a new task with the same folder and reinstall dependencies.</p>
      <label class="switch"><input type="checkbox" data-setting="auto" ${st.auto ? raw('checked') : ''} ${st.auto_locked ? raw('disabled') : ''}>
        <span><strong>Auto mode</strong>
        <span class="why">Don't stop to ask about steps your rules mark for review. Denied steps stay denied.${st.auto_locked ? ' Turned on when Raygent was started.' : ''}</span></span></label>
    </section>

    <section class="sec"><h2>Instructions</h2>
      <p class="why">AGENT.md: standing instructions read at the start of every session.</p>
      <form id="agentmd" class="editor"><textarea name="text" rows="10" spellcheck="false">${st.agent_md}</textarea>
        <div class="row-actions"><button type="submit" class="save">Save instructions</button></div></form>
    </section>

    <section class="sec"><h2>Rules</h2>
      <p class="why">What the agent may do. A save is checked first, against the rule tests too; a broken ruleset is never kept.</p>
      <div class="tabs" role="tablist">${st.rules.map((r) => html`<button type="button" role="tab" class="tab" aria-selected="${r.name === sel ? 'true' : 'false'}" data-rulefile="${r.name}">${r.name}</button>`)}</div>
      ${rf ? html`<form id="rulefile" class="editor" data-name="${rf.name}"><textarea name="text" rows="16" spellcheck="false" class="code">${rf.text}</textarea>
        <div class="row-actions"><button type="submit" class="save">Save ${rf.name}</button></div></form>` : ''}
      <h3>Why is a call allowed?</h3>
      <form id="explain" class="explain"><input name="call" placeholder="e.g. write ~/.ssh/config, shell, fetch example.com" value="${state.explainCall || ''}"><button type="submit" class="mini mini-go">Explain</button></form>
      ${state.explainOut ? html`<pre class="item-body">${state.explainOut}</pre>` : ''}
    </section>`}

    <section class="sec"><h2>About</h2>
      <dl class="facts">
        <dt>Node</dt><dd>${s.node || ''}</dd>
        <dt>Version</dt><dd>${s.version || ''}</dd>
        <dt>Model</dt><dd>${s.model_configured ? (s.model || 'set up') : 'not set up'}</dd>
        ${st.host || st.client_only ? '' : html`<dt>Shell</dt><dd>${sb.available ? (sb.reason || 'on') : 'off'}</dd>`}
      </dl>
    </section>`);
  afterSettingsRender();
}

function speechSetup(picker, note, controls) {
  const st = state.settings;
  const device = st.host || 'local';
  const runner = st.devices?.find(d => d.id === st.host)?.name || st.host_name || 'this computer';
  const chooser = $('settings-body').querySelector('[data-host]');
  const original = chooser?.value;
  const current = () => picker.isConnected && !$('settings').hidden &&
    (state.settings?.host || 'local') === device && chooser?.value === original;
  const action = (label, fn) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'mini';
    button.textContent = label;
    button.onclick = () => { if (current()) fn(); };
    controls.append(button);
  };
  function retry(message) {
    note.textContent = message;
    controls.replaceChildren();
    action('Check again', check);
  }
  function confirmInstall() {
    controls.replaceChildren();
    note.textContent = `Download optional Kokoro English on ${runner}? About 333 MiB from GitHub, verified before installation. Allow 800 MiB free (382 MiB installed). Piper stays available.`;
    action('Cancel', check);
    action(`Download and install on ${runner}`, () => request('install'));
  }
  async function request(op) {
    if (!current()) return;
    controls.replaceChildren();
    if (op === 'install') note.textContent = `Starting installation on ${runner}…`;
    try {
      const r = await fetch('/api/runner-kokoro', {method:'POST', redirect:'error',
        headers:{'Content-Type':'application/json','X-Raygent-Settings':'model'},
        body:JSON.stringify({device,op})});
      if (!r.ok) throw new Error();
      const s = await r.json();
      if (!current()) return;
      if (s.device !== device) throw new Error();
      switch (s.phase) {
        case 'running':
          note.textContent = `${runner} · ${s.message}`;
          setTimeout(() => request('status'), 1250);
          break;
        case 'installed':
          return check(true);
        case 'available':
        case 'failed':
          note.textContent = s.message || 'Optional English voice · 333 MiB download · 800 MiB free space needed.';
          action(`${s.phase === 'failed' ? 'Retry' : 'Install'} Kokoro on ${runner}`, confirmInstall);
          break;
        default:
          retry(s.message || 'This runner cannot install Kokoro.');
      }
    } catch { retry('Could not confirm installation. Check runner connectivity and update Raygent on both devices.'); }
  }
  async function check(verify = false) {
    controls.replaceChildren();
    note.textContent = `Checking speech on ${runner}…`;
    try {
      const response = await voiceFetch('status');
      const s = await response.json();
      if (!current()) return;
      picker.options[1].disabled = !s.ready || !s.kokoro;
      if (!s.ready) return retry(s.error || 'Speech unavailable on this runner.');
      if (s.kokoro) {
        note.textContent = `Kokoro installed on ${runner}. Select Kokoro above to use it, or choose Piper to switch back.`;
        return;
      }
      if (verify) return retry('The selected runner has not confirmed speech availability.');
      if (!s.kokoro_install) return retry('This runner requires a Linux x64 Raygent release with the Kokoro helper.');
      await request('status');
    } catch { retry('Cannot reach speech on the selected runner.'); }
  }
  check();
}

function schedulesPanel(panel, st) {
  const Session = state.libChat ? '' : state.cur;
  const Device = st.host || '';
  const target = state.sessions.find(s => s.id === Session && !s.archived && !s.chat_parent);
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  let rows = [], busy = false;
  function show(edit = {}) {
    render(panel, html`<h2>Schedules &amp; hooks</h2>
      <p class="why">${st.host_name || 'This runner'} · Open a chat or dedicated Coder task to add a schedule. Saved jobs start disabled. Enabling permits metered model calls with that conversation’s history. Runs can use this conversation’s tools and shell unattended under its current permissions. Tool results may reach the model provider. Normal approvals and denials apply.</p>
      <button class="mini" data-job="list">Refresh status</button>
      ${rows.map(j => html`<article>
        <h3>${state.sessions.find(s => s.id === j.Session)?.title || j.Session}</h3>
        <p>${j.Enabled ? 'Enabled' : 'Disabled'} · ${j.Kind || j.When} · ${j.Zone} · ${j.Model}</p>
        <p class="why">${j.Project || 'Chat'} · ${j.Node} · ID <code>${j.ID}</code></p>
        <p>${j.Prompt}</p>
        <p class="why">${j.Used}/${j.Limit} starts per UTC day ${j.Enabled && Date.parse(j.Next)>0 ? '· Next ' + new Date(j.Next).toLocaleString([], {timeZone:j.Zone}) : ''}</p>
        <details><summary>${j.History[0]}</summary>${j.History.slice(1).map(h => html`<p>${h}</p>`)}</details>
        ${j.Enabled ? html`<button class="mini" data-id="${j.ID}" data-job="pause">Pause</button>
          <button class="mini" data-id="${j.ID}" data-job="cancel">Cancel run</button>`
          : html`<button class="mini" data-id="${j.ID}" data-job="enable">Enable paid or local runs</button>
          <button class="mini" data-id="${j.ID}" data-job="edit">Edit</button>
          <button class="mini" data-id="${j.ID}" data-job="remove">Delete</button>`}
      </article>`)}
      ${target || edit.ID ? html`<form data-job-form>
        <h3>${edit.ID ? 'Edit' : 'New'} · ${edit.Session || target.title || Session}</h3>
        <label>Fixed owner instructions<textarea name="Prompt" required maxlength="4096" rows="3">${edit.Prompt || ''}</textarea></label>
        <label>Time zone<input name="Zone" required value="${edit.Zone || zone}"></label>
        <label>Schedule · leave empty for a hook<input name="When" placeholder="0 7 * * * or 6h or RFC3339" value="${edit.When || ''}"></label>
        <label>Hook · exact event name<input name="Kind" placeholder="pass_complete" value="${edit.Kind || ''}"></label>
        <label>Maximum starts per UTC day<input name="Limit" type="number" min="1" max="24" required value="${edit.Limit || 1}"></label>
        <button class="mini mini-go" type="submit">Save disabled</button>
      </form>` : ''}
      <p role="status" class="why"></p>`);
    const form = panel.querySelector('form');
    if (form) form.onsubmit = e => {
      e.preventDefault();
      const fields = Object.fromEntries(new FormData(form));
      change({ ...fields, Limit:Number(fields.Limit), Session:edit.Session || Session, ID:edit.ID, Revision:edit.Revision, Op:edit.ID?'edit':'create' });
    };
  }
  async function change(q) {
    if (busy || !panel.isConnected) return;
    busy = true;
    try {
      const res = await fetch('/api/schedules', {method:'POST',headers:{'Content-Type':'application/json','X-Raygent-Settings':'access'},body:JSON.stringify({...q, Device})});
      if (!res.ok) throw Error();
      rows = (await res.json()).Jobs || [];
      show();
    } catch {
      panel.querySelector('[role=status]').textContent='Schedules unavailable or changed. Check the selected runner, permission and time zone. Choose either an event or a time.';
    } finally { busy=false; }
  }
  panel.onclick = e => {
    const b = e.target.closest('[data-job]');
    if (!b || busy) return;
    const Op=b.dataset.job, ID=b.dataset.id, row=rows.find(j=>j.ID===ID);
    if (Op==='edit') return show(row);
    if (Op==='remove' && !confirm('Delete this disabled schedule and its event history?')) return;
    change({Op,ID,Revision:row?.Revision, SessionTools:Op==='enable'});
  };
  show();
  change({Op:'list'});
}

function afterSettingsRender() {
 const jobsPanel=$('settings-body').querySelector('[data-jobs]');
 if(jobsPanel) schedulesPanel(jobsPanel,state.settings);
  const daily = $('settings-body').querySelector('[data-daily]');
  if (daily) planningPanel(daily, state.settings);
  const provider = $('settings-body').querySelector('[data-call-provider]');
  if (provider) {
    provider.value = liveSelected() ? 'live' : 'local';
    provider.onchange = () => localStorage.setItem('raygent.callProvider', provider.value);
    if (lastLive?.fragments.length) {
      $('live-history').hidden = false;
      $('live-history').querySelector('pre').textContent = lastLive.fragments.map(f =>
        Math.floor(f.start / 1000) + 's ' + (f.speaker === 'input' ? 'You' : 'Live') + ' · ' + f.text).join('\n');
    }
  }
  const picker = $('settings-body').querySelector('[data-speech]');
  if (picker) {
    const note = $('settings-body').querySelector('[data-speech-note]');
    picker.value = usesKokoro() ? 'kokoro' : 'piper';
    picker.onchange = () => {
      localStorage.setItem('raygent.voice', picker.value);
      reader.stop();
    };
    speechSetup(picker, note, $('settings-body').querySelector('[data-kokoro-actions]'));
  }
  for (const f of $('settings-body').querySelectorAll('form.setup')) {
    cats.select(f.dataset.role, usesMain(f) ? '' : formBase(f));
    updatePicker(f);
    refreshCatalog(f.dataset.role, f);
  }
}

$('status-btn').addEventListener('click', openSettings);
$('settings-back').addEventListener('click', closeSettings);

$('settings-body').addEventListener('change', async (e) => {
  const t = e.target;
  if (t.name === 'credential' && t.form?.hasAttribute('data-runner-model')) {
    const key = t.form.elements.namedItem('key');
    key.value = '';
    key.disabled = t.value !== 'new';
    key.required = !key.disabled;
    key.closest('label').hidden = key.disabled;
    return;
  }
  if (t.id === 'agent-icon-file') {
    const file = t.files?.[0];
    t.value = '';
    if (!file) return;
    try {
      state.settings = await call('raygent.save_settings', { agent_icon: await iconDataURL(file) });
      showAgentIcon();
      toast('Picture saved.');
      renderSettings();
      renderTimeline();
    } catch (err) { fail(err); }
    return;
  }
  if (t.matches('[data-appearance-choice]')) { setAppearance(t.value); return; }
  if (t.dataset.notices !== undefined) {
    try {
      state.settings = await call('raygent.save_settings', t.value === 'off' ? {notify: false} : {notify: true, notify_device: t.value});
      toast('Notification setting saved.');
    } catch (err) { fail(err); renderSettings(); }
    return;
  }
  if (t.dataset.host !== undefined) {
    const opt = t.selectedOptions[0];
    try {
      if (state.files.length) {
        renderSettings();
        toast('Send or remove attached files before changing runners.');
        return;
      }
      keepDraft();
      reader.stop();
      if (voice.on) endCall();
      state.settings = await call('raygent.save_settings', { host: { id: t.value, name: opt?.dataset.name || '' } });
      toast(state.settings.host ? `Runner selected · ${state.settings.host_name}` : state.settings.client_only ? 'Checking paired computers…' : 'Using this device.');
      setTimeout(() => location.reload(), 500);
    } catch (err) { fail(err); }
    return;
  }
  if (t.dataset.provider !== undefined) {
    const f = t.closest('form'), url = f.querySelector('[name=base_url]');
    if (t.value !== 'custom') url.value = t.value;
    if (t.value === 'custom') { url.value = ''; url.focus(); }
    resetProtocol(f);
    // A new provider: its own list, and no key typed for the one before.
    const k = f.querySelector('[name=key]');
    if (normBase(url.value) !== (f.dataset.keyFor || '')) k.value = '';
    cats.select(f.dataset.role, formBase(f));
    if ($mm.hidden === false && mmFor?.form === f) { $mm.hidden = true; mmFor = null; }
    refreshCatalog(f.dataset.role, f);
    return;
  }
  if (t.dataset.key !== undefined) {
    const f = t.closest('form');
    if (t.value.trim()) refreshCatalog(f.dataset.role, f, true);
  }
  if (!t.dataset.setting) return;
  try {
    state.settings = await call('raygent.save_settings', { [t.dataset.setting]: t.checked });
    toast(t.checked ? `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} on. The agent restarted.` : `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} off. The agent restarted.`);
    await loadStatus();
    renderSettings();
  } catch (err) { fail(err); t.checked = !t.checked; }
});

globalThis.raygentSolResult = (msg) => toast(msg, { kind: 'error' });

$('settings-body').addEventListener('click', async (e) => {
  if (e.target.closest('[data-check-voice-control]')) {
    if (state.settings?.host && !state.settings.host_auto) globalThis.RaygentAndroid?.checkVoiceControl?.(state.settings.host);
    return;
  }
  if (e.target.closest('[data-discover]')) {
    const select = $('settings-body').querySelector('[data-host]');
    select.value = '';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    return;
  }
  if (e.target.closest('#agent-icon-clear')) {
    try {
      state.settings = await call('raygent.save_settings', { agent_icon: '' });
      showAgentIcon();
      toast("The agent uses Raygent's mark again.");
      renderSettings();
      renderTimeline();
    } catch (err) { fail(err); }
    return;
  }
  const sb = e.target.closest('[data-sol]');
  if (sb && globalThis.RaygentAndroid) {
    if (sb.dataset.sol === 'on') RaygentAndroid.connectSol(); else RaygentAndroid.disconnectSol();
    return;
  }
  const gb = e.target.closest('[data-gpt]');
  if (gb) {
    gb.disabled = true;
    try {
      if (gb.dataset.gpt === 'login') {
        const { url } = await call('raygent.chatgpt_login', {});
        window.open(url, '_blank', 'noopener');
        await loadGPT();
        renderSettings();
        gptFollow();
      } else {
        state.gpt = await call('raygent.chatgpt_logout', {});
        toast('Signed out of ChatGPT; the sign-in was revoked and its tokens deleted on this device.');
        await loadStatus();
        renderSettings();
      }
    } catch (err) { fail(err); await loadGPT(); renderSettings(); }
    return;
  }
  const tab = e.target.closest('[data-rulefile]');
  if (tab) { state.ruleSel = tab.dataset.rulefile; renderSettings(); return; }
  if (e.target.closest('[data-drop-cheap]')) {
    try { await call('raygent.setup', { role: 'cheap', base_url: '', model: '' }); toast('The cheap model now uses the main model.'); await loadSettings(); } catch (err) { fail(err); }
  }
});

$('settings-body').addEventListener('submit', async (e) => {
  const gf = e.target.closest('[data-gpt-use]');
  if (gf) {
    e.preventDefault();
    try {
      state.gpt = await call('raygent.chatgpt_use', { role: 'main', model: new FormData(gf).get('model') });
      toast('The main model now uses your ChatGPT plan. The agent restarted.');
      await loadSettings();
      await loadStatus();
    } catch (err) { fail(err); }
    return;
  }
  e.preventDefault();
  const f = e.target, data = new FormData(f);
  const btn = f.querySelector('button[type=submit]');
  if (btn) btn.disabled = true;
  try {
    if (f.hasAttribute('data-runner-model')) {
      const device = f.dataset.runnerModel, chooser = $('settings-body').querySelector('[data-host]');
      const status = f.querySelector('[role=status]');
      if (!chooser || chooser.disabled || state.settings.host !== device || chooser.value !== (state.settings.host_auto ? '' : device)) {
        status.textContent = 'Runner changed. Reopen Settings.';
        return;
      }
      chooser.disabled = true;
      status.textContent = 'Saving on the selected runner…';
      const body = JSON.stringify({device, ...protocolValues(data), base_url:data.get('base_url'), model:data.get('model'),
        key:data.get('key') || '', reuse:data.get('credential') === 'reuse'});
      f.elements.namedItem('key').value = '';
      try {
        const res = await fetch('/api/runner-model', {method:'POST', redirect:'error', headers:{
          'Content-Type':'application/json', 'X-Raygent-Settings':'model'}, body});
        if (res.status !== 204) throw new Error();
      } catch {
        status.textContent = 'Save unconfirmed. Check Sol manager permission, pairing, runner version and endpoint. Reuse needs the exact saved URL and an unlocked credential.';
        return;
      } finally { chooser.disabled = false; }
      toast('Model saved on ' + state.settings.host_name + '.');
      await Promise.all([loadStatus(), loadSettings()]);
    } else if (f.classList.contains('setup')) {
      if (f.dataset.role === 'main' && !String(data.get('model')).trim()) { toast('Choose a model, or enter its name by hand.', { kind: 'error' }); f.querySelector('[data-picker]:not([hidden]), [name=model]:not([hidden])')?.focus(); return; }
      await call('raygent.setup', { role: f.dataset.role, ...protocolValues(data), base_url: data.get('base_url'), model: data.get('model'), key: data.get('key'), solcrypt: data.get('solcrypt') === 'on' });
      toast('Model saved. The agent restarted.');
      await Promise.all([loadStatus(), loadSettings()]);
    } else if (f.id === 'agent-name') {
      state.settings = await call('raygent.save_settings', { agent_name: data.get('name') });
      toast(`Saved. The agent is ${agentName(state.settings)}.`);
      renderTimeline();
    } else if (f.id === 'workdir') {
      state.settings = await call('raygent.save_settings', { workdir: data.get('dir') });
      toast('Working folder saved. The agent restarted there.');
      renderSettings();
    } else if (f.id === 'agentmd') {
      state.settings = await call('raygent.save_settings', { agent_md: data.get('text') });
      toast('Instructions saved. New sessions use them.');
    } else if (f.id === 'rulefile') {
      state.settings = await call('raygent.save_settings', { rule_file: { name: f.dataset.name, text: data.get('text') } });
      toast(`${f.dataset.name} saved. The agent restarted with the new rules.`);
      renderSettings();
    } else if (f.id === 'explain') {
      state.explainCall = data.get('call');
      state.explainOut = (await call('raygent.explain', { call: state.explainCall })).text;
      renderSettings();
    }
  } catch (err) { fail(err); } finally { if (btn) btn.disabled = false; }
});

$notes.addEventListener('click', (e) => { if (e.target.closest('[data-open-setup]')) showStatus(); });

// ---------- memory & skills ----------

const SKILL_GROUPS = [
  { state: 'pending', title: 'Waiting for your review', empty: '' },
  { state: 'active', title: 'Skills', empty: 'No skills yet. Raygent drafts one when it does the same kind of work twice, or use “Make a skill” on a finished task.' },
  { state: 'candidate', title: 'Seen once', empty: '' },
  { state: 'archived', title: 'Archived', empty: '' },
];

async function loadLearned() {
  try { state.learned = await call('raygent.learned', {}); } catch (e) {
    state.learned = null;
    $('learned-body').textContent = e?.message || 'Memory unavailable. Check the selected runner.';
    return;
  }
  const pending = state.learned.skills.filter((s) => s.state === 'pending').length;
  render($('learned-count'), pending ? html`${pending}` : html``);
  renderLearned();
}

function memoryEditor(m, panel) {
  if (!panel.memory_device || !m.text.startsWith('# ')) return html`<pre class="item-body">${m.text}</pre>`;
  const body = m.text.substring(m.text.indexOf('\n') + 1).trim();
  return html`<form class="editor" data-memory="${m.name}">
    <textarea aria-label="Edit ${m.name}" rows="5">${body}</textarea>
    <p class="why" role="status">Use in new sessions. Keep passwords and keys out of memory.</p>
    <button class="mini mini-go" type="submit">Save on ${panel.memory_name || 'runner'}</button>
  </form>`;
}

$('learned-body').addEventListener('submit', async e => {
  const form = e.target.closest('[data-memory]');
  if (!form) return;
  e.preventDefault();
  const panel = state.learned;
  const fact = panel.memories.find(m => m.name === form.dataset.memory);
  const input = form.querySelector('textarea'), status = form.querySelector('[role=status]');
  const body = input.value.trim();
  if (!fact || !body) { status.textContent = 'Enter the corrected facts.'; return; }
  const button = form.querySelector('button');
  button.disabled = true;
  input.readOnly = true;
  try {
    const response = await fetch('/api/memory-correction', {
      method: 'POST', headers: {'Content-Type':'application/json', 'X-Raygent-Settings':'memory'},
      body: JSON.stringify({ device: panel.memory_device, name: fact.name, before: fact.text,
        after: fact.text.split('\n')[0] + '\n\n' + body }),
    });
    if (!response.ok) throw new Error(await response.text());
    toast('Memory corrected for new sessions.');
    await loadLearned();
  } catch (err) {
    status.textContent = err?.message || 'Save unconfirmed. Keep your edit and check the runner.';
  } finally { button.disabled = false; input.readOnly = false; }
});

function renderLearned() {
  const L = state.learned;
  if (!L) return;
  if (L.shared || state.status?.remote || state.settings?.host) {
    render($('learned-body'), html`
      <p class="why">Shared memory and active skills on ${L.memory_name || state.settings?.host_name || state.status?.node || 'the runner'}.</p>
      <section class="group"><h3>Memory</h3>
        ${L.memories.map(m => html`<details class="item"><summary>${m.name}</summary>${memoryEditor(m, L)}</details>`)}
      </section>
      <section class="group"><h3>Skills</h3>
        ${L.skills.map(s => html`<p class="why"><strong>${s.name}</strong> · ${s.description}</p>`)}
      </section>
      ${!L.memories.length && !L.skills.length ? html`<p class="why">No entries available. Check the runner connection and version.</p>` : ''}`);
    return;
  }
  const skill = (s) => html`<details class="item" data-key="sk-${s.name}" ${state.open.has('sk-' + s.name) ? raw('open') : ''}>
    <summary><span class="item-name">${s.name}</span><span class="item-desc">${s.description || ''}</span>
      <span class="item-meta">${s.pinned ? 'pinned' : ''}${s.uses ? html` ${s.uses} use${s.uses === 1 ? '' : 's'}` : ''}</span></summary>
    <pre class="item-body">${s.body}</pre>
    <div class="item-actions">${{
      pending: [['approve', 'Approve'], ['reject', 'Reject']],
      candidate: [['approve', 'Make it a skill'], ['reject', 'Dismiss']],
      active: [[s.pinned ? 'unpin' : 'pin', s.pinned ? 'Unpin' : 'Pin'], ['archive', 'Archive']],
      archived: [['restore', 'Restore']],
    }[s.state].map(([a, label]) => html`<button type="button" class="mini ${a === 'approve' ? 'mini-go' : ''}" data-skill="${s.name}" data-revision="${s.revision || ''}" data-act="${a}">${label}</button>`)}</div>
  </details>`;
  render($('learned-body'), html`
    <p class="why">Raygent learns after each task, on its own, with your cheap model. Nothing is learned from a task that read untrusted content.</p>
    ${SKILL_GROUPS.map((g) => {
      const list = L.skills.filter((s) => s.state === g.state);
      if (!list.length && !g.empty) return '';
      return html`<section class="group"><h3>${g.title}</h3>${list.length ? list.map(skill) : html`<p class="why">${g.empty}</p>`}</section>`;
    })}
    <section class="group"><h3>Memory</h3>
      ${L.memories.length ? L.memories.map((m) => html`<details class="item" data-key="mem-${m.name}" ${state.open.has('mem-' + m.name) ? raw('open') : ''}>
        <summary><span class="item-name">${m.name}</span><span class="item-desc">${m.text.replace(/^#.*\n+/, '').split('\n')[0]}</span></summary>
        ${memoryEditor(m, L)}
        <div class="item-actions"><button type="button" class="mini mini-no" data-forget="${m.name}">Forget</button></div>
      </details>`) : html`<p class="why">Nothing remembered yet. Facts about you and your projects show up here as Raygent learns them.</p>`}
    </section>`);
}

$('learned-btn').addEventListener('click', async () => { await loadLearned(); $('learned').show(); });
$('learned-body').addEventListener('toggle', (e) => {
  const d = e.target;
  if (d instanceof HTMLDetailsElement && d.dataset.key) { if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key); }
}, true);
$('learned-body').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-skill],[data-forget]');
  if (!b) return;
  try {
    state.learned = b.dataset.forget
      ? await call('raygent.forget', { name: b.dataset.forget })
      : await call('raygent.skill', { name: b.dataset.skill, action: b.dataset.act, revision: b.dataset.revision });
    renderLearned();
    loadLearned();
  } catch (err) { fail(err); }
});
async function makeSkill() {
  if (!state.cur) return;
  const session = state.cur;
  if (!confirm('Match the last successful Workbox conversion to one double-quoted input (trim, spacing or case), then test the steps on synthetic text in the offline Workbox? Requires Workbox and Skills. The draft stays pending for review.')) return;
  toast('Checking the recipe in the Workbox…');
  try {
    const out = await call('raygent.draft_skill', { session });
    if (session !== state.cur) return;
    state.open.add('sk-' + out.skill);
    await loadLearned();
    $('learned').show();
    $('learned-body').querySelector('[data-key="sk-' + CSS.escape(out.skill) + '"]')?.scrollIntoView({ block: 'nearest' });
  } catch (err) { fail(err); }
}

// ---------- the Coder handoff ----------
// Owner-only handoff. A model reply supplies editable plain text only.
function linkedCoder(id) {
  return id && state.sessions.find(s => s.chat_parent === id && s.mode === 'coder');
}
function coderProposal() {
  for (let i = state.tl.items.length - 1; i >= 0; i--) {
    const item = state.tl.items[i];
    if (item.kind === 'user') break;
    if (item.kind !== 'tool' || item.call.tool !== 'coder_task' || item.status !== 'ok') continue;
    try {
      const q = JSON.parse(item.call.arguments);
      if (q.action === 'propose' && typeof q.name === 'string' && typeof q.brief === 'string') return q;
    } catch { /* redaction may leave an unreadable draft */ }
  }
  return null;
}
let dispatch;
async function reviewCoder(chat, source = null) {
  if (!state.settings) await loadSettings(false);
  if (!state.settings || chat !== state.cur) return;
  const device = state.settings.host || '';
  if (state.settings.client_only && !device) return fail(new Error('Select a runner in Settings.'));
  const reply = turns(state.tl.items).at(-1)?.parts.filter(p => p.kind === 'assistant').map(p => p.text).join('\n').trim() || '';
  const [name, ...lines] = reply.split('\n');
  if (source && (live !== source || device !== liveDevice || !canDispatch())) return;
  dispatch = {chat, device, live:source};
  $('dispatch-end').hidden = !source;
  $('dispatch-runner').textContent = 'Chat runner · ' + (device ? (state.settings.host_name || device) : 'This device');
  const proposal = coderProposal();
  $('dispatch-name').value = proposal?.name || name.slice(0, 120);
  $('dispatch-brief').value = proposal?.brief || (lines.join('\n').trim() || reply).slice(0, 7000);
  if (source) {
    $('dispatch-name').value = 'Voice request';
    $('dispatch-brief').value = source.input.slice(-7000);
  }
  $('dispatch-project').value = '';
  resetDispatch();
  $('dispatch-dialog').show();
}
function resetDispatch() {
  dispatch.checked = null;
  $('dispatch-review').textContent = '';
  $('dispatch-error').hidden = true;
  $('dispatch-submit').textContent = 'Check project';
}
$('dispatch-close').onclick = () => $('dispatch-dialog').close();
$('dispatch-form').oninput = resetDispatch;
$('dispatch-form').onsubmit = async e => {
  e.preventDefault();
  const d = dispatch, button = $('dispatch-submit');
  if (!d || button.disabled) return;
  const path = $('dispatch-project').value.trim();
  const name = $('dispatch-name').value.trim(), brief = $('dispatch-brief').value.trim();
  button.disabled = true;
  $('dispatch-error').hidden = true;
  try {
    if (d.live && (d.live !== live || !canDispatch())) throw new Error('Call or project context changed.');
    if (!name || !brief || !path) throw new Error('Enter a project, name and instructions.');
    if (state.cur !== d.chat || d.device !== (state.settings?.host || '')) throw new Error('Runner or Chat changed. Reopen this dialog.');
    if (!d.checked) {
      const checked = await folderRequest({device:d.device, path});
      if (d !== dispatch || path !== $('dispatch-project').value.trim()) return;
      if (!checked.path || checked.missing || !checked.identity || !['none','pasta'].includes(checked.network))
        throw new Error('Choose an existing project on an updated runner.');
      d.checked = checked;
      $('dispatch-review').textContent = checked.path + ' mounts read/write at /work in a dedicated container. ' +
        (checked.network === 'pasta' ? 'Internet enabled. Code can send data.' : 'Offline.');
      button.textContent = 'Approve and start';
      return;
    }
    const {identity, network, path:project} = d.checked;
    const task = {chat:d.chat, device:d.device, identity, network, project, name, brief, approved:true};
    startingCoders.add(d.chat);
    $('dispatch-dialog').close();
    renderHead();
    const out = await admitSend('coder.' + d.chat, JSON.stringify(task),
      request_id => folderRequest({...task, request_id}, '/api/chat-coder'));
    if (live && live === d.live && out.session) {
      live.job = out.session;
      live.status(linkedCoder(d.chat)?.coder_status || out.status);
      renderCall();
    }
    startingCoders.delete(d.chat);
    if (d.chat === state.cur && !linkedCoder(d.chat)) {
      render($('coder-bar'), html`<span role="status">Coder · ${out.status} · ${out.session}</span>`);
      $('coder-bar').hidden = false;
    }
  } catch (err) {
    if (startingCoders.delete(d.chat)) {
      renderHead();
      fail(new Error('Coder start unconfirmed. Check history before retrying. ' + err.message));
      return;
    }
    if (dispatch !== d) return;
    resetDispatch();
    $('dispatch-error').textContent = err.message;
    $('dispatch-error').hidden = false;
  } finally { button.disabled = false; }
};

// New coding task and Continue in Coder open the same dialog: it says what carries over (for a
// chat, its title and last exchange as text; nothing else), asks for the device and folder,
// and calls raygent.coder_prepare, which starts nothing. Then a separate, empty Coder task
// opens with that first message in the composer; it runs only when you send it. A chosen
// device that can't be reached is an error here, never a quiet switch to this device.

const coderDlg = { from: null, draft: '' };
async function openCoderDialog({ from = null }) {
  dictating.discard();
  hideMenu();
  closeDrawer(false);
  coderDlg.from = from;
  coderDlg.draft = from ? '' : $text.value.trim();
  const fromInfo = from && state.sessions.find((x) => x.id === from);
  $('coder-dialog').querySelector('h2').textContent = from ? 'Continue in Coder' : 'New coding task';
  $('cf-intro').textContent = 'Project files persist. Installed packages stay with each task.';
  $('cf-carry').textContent = from
    ? `The title of “${fromInfo?.title || 'this chat'}” and its last exchange go into your first message as text, which you can edit before sending. No files, artifacts or permissions carry over.`
    : coderDlg.draft ? 'Your draft goes into the first message; you can edit it before sending.' : 'Nothing: the task starts empty.';
  const pre = $('cf-preview');
  pre.hidden = true;
  $('cf-error').hidden = true;
  $('cf-open').disabled = false;
  $('coder-dialog').show();
  if (!state.settings) await loadSettings(false);
  const st = state.settings || {};
  render($('cf-device'), html`<option value="">${st.client_only ? 'Choose automatically' : 'This device'}${!st.client_only && state.status?.node ? ` (${state.status.node})` : ''}</option>
    ${(st.devices || []).map((d) => html`<option value="${d.id}" ${d.id === st.host ? raw('selected') : ''}>${runnerLabel(d)}</option>`)}`);
  $('cf-device').value = st.host || '';
  $('cf-folder').value = '';
  coderFields();
  if (from) {
    try {
      const out = await call('raygent.coder_prepare', { session: from }, { dryRun: true });
      pre.textContent = out.draft;
      pre.hidden = !out.draft;
    } catch { /* the preview is shown when the task opens */ }
  }
}

let folderSeq = 0;
let missingFolder;
function clearMissingFolder() {
  missingFolder = null;
  $('cf-create-path').hidden = true;
}
function offerMissingFolder(checked, device, entered) {
  missingFolder = { checked, device, entered };
  $('cf-error').textContent = 'Directory does not exist on this runner: ' + checked.path;
  $('cf-error').hidden = false;
  $('cf-create-path').hidden = false;
  $('cf-create-path').focus();
}
$('cf-folder').addEventListener('input', () => {
  ++folderSeq;
  clearMissingFolder();
  $('cf-error').hidden = true;
  $('cf-open').disabled = false;
});
$('cf-create-path').addEventListener('click', async () => {
  const todo = missingFolder, seq = ++folderSeq;
  if (!todo || todo.device !== $('cf-device').value || todo.entered !== $('cf-folder').value.trim()) return;
  $('cf-create-path').disabled = true;
  $('cf-open').disabled = true;
  try {
    const out = await folderRequest({device: todo.device, path: todo.checked.path, create: true, identity: todo.checked.identity});
    if (seq !== folderSeq) return;
    if (out.missing || out.path !== todo.checked.path) throw new Error('The runner did not confirm the folder was created.');
    $('cf-folder').value = out.path;
    clearMissingFolder();
    $('cf-error').hidden = true;
    $('cf-open').focus();
  } catch (err) {
    if (seq === folderSeq) {
      clearMissingFolder();
      $('cf-error').textContent = err.message;
      $('cf-error').hidden = false;
    }
  } finally {
    $('cf-create-path').disabled = false;
    if (seq === folderSeq) $('cf-open').disabled = false;
  }
});
function closeNewFolder() {
  ++folderSeq;
  clearMissingFolder();
  $('cf-new').setAttribute('aria-expanded', 'false');
  $('cf-create').hidden = true;
  $('cf-folder').disabled = $('cf-device').disabled = $('cf-new').disabled = $('cf-open').disabled = false;
  $('cf-parent').replaceChildren();
  $('cf-name').value = '';
  $('cf-error').hidden = true;
}
async function folderRequest(data, path = '/api/project-folder') {
  const res = await fetch(path, { method: 'POST', redirect: 'error', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(data) });
  if (!res.ok) throw new Error((await res.text()).trim() || 'Runner unavailable');
  return res.json();
}
function folderPath() {
  const name = $('cf-name').value, parent = $('cf-parent').value;
  const valid = parent && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(name);
  $('cf-path').textContent = valid ? 'Create ' + parent + '/' + name + ' on ' + $('cf-device').selectedOptions[0].textContent
    : 'Use one name starting with a letter or number. Dots, underscores and hyphens are allowed.';
  $('cf-mkdir').disabled = !valid;
}
$('cf-name').addEventListener('input', folderPath);
$('cf-name').addEventListener('keydown', e => { if (e.key === 'Enter') e.preventDefault(); });
$('cf-parent').addEventListener('change', folderPath);
$('cf-new').addEventListener('click', async () => {
  if (!$('cf-create').hidden) { closeNewFolder(); return; }
  const device = $('cf-device').value, seq = ++folderSeq;
  $('cf-error').hidden = true;
  $('cf-new').disabled = true;
  try {
    if (!device && state.settings?.client_only) throw new Error('Select a runner first.');
    const result = await folderRequest({device});
    if (seq !== folderSeq) return;
    if (!result.parents?.length) throw new Error('No available project parents on this runner. Choose an existing folder.');
    for (const p of result.parents) {
      const opt = new Option(p.path, p.path);
      opt.dataset.identity = p.identity;
      $('cf-parent').append(opt);
    }
    $('cf-create').hidden = false;
    $('cf-new').setAttribute('aria-expanded', 'true');
    $('cf-open').disabled = true;
    folderPath();
    $('cf-name').focus();
  } catch (err) {
    if (seq === folderSeq) { $('cf-error').textContent = err.message; $('cf-error').hidden = false; }
  } finally { if (seq === folderSeq) $('cf-new').disabled = false; }
});
$('cf-mkdir').addEventListener('click', async () => {
  const device = $('cf-device').value, seq = ++folderSeq;
  const parent = $('cf-parent').value, identity = $('cf-parent').selectedOptions[0].dataset.identity;
  const name = $('cf-name').value;
  $('cf-error').hidden = true;
  const controls = ['cf-new','cf-device','cf-folder','cf-mkdir','cf-parent','cf-name'];
  for (const id of controls) $(id).disabled = true;
  try {
    const out = await folderRequest({device,parent,identity,name});
    if (seq !== folderSeq || device !== $('cf-device').value || out.path !== parent + '/' + name) return;
    $('cf-folder').value = out.path;
    closeNewFolder();
    $('cf-open').focus();
  } catch (err) {
    if (seq === folderSeq) { $('cf-error').textContent = err.message; $('cf-error').hidden = false; }
  } finally { for (const id of controls) $(id).disabled = false; }
});

function coderFields() {
  closeNewFolder();
  const label = $('cf-device').selectedOptions[0]?.textContent || 'selected runner';
  $('cf-note').textContent = label + ' · Only this folder mounts at /work. New tasks have curl and internet unless restricted. Code can send data. Nothing runs until you send.';
}
$('cf-device').addEventListener('change', () => { $('cf-folder').value = ''; coderFields(); });

function newTask(prompt) {
  const mode = state.libChat ? 'chat' : state.mode;
  if (mode !== 'coder') return { prompt, mode };
  const p = state.coderProject;
  if (!p?.path || p.device !== (state.settings?.host || '')) throw new Error('Choose a project on the current runner in New coding task.');
  return { prompt, mode, project: p.path, project_device: p.device, project_access:p.access };
}
$('cf-cancel').addEventListener('click', () => $('coder-dialog').close());

$('coder-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!$('cf-create').hidden) return;
  const st = state.settings || {}, device = $('cf-device').value;
  const args = { device };
  const project = { path: $('cf-folder').value.trim(), device };
  if (!project.path || (st.client_only && !device)) {
    $('cf-error').hidden = false;
    $('cf-error').textContent = 'Select a runner and enter a project directory.';
    return;
  }
  if (coderDlg.from) args.session = coderDlg.from;
  if (coderDlg.draft) args.draft = coderDlg.draft;
  const seq = ++folderSeq;
  clearMissingFolder();
  $('cf-open').disabled = true;
  $('cf-error').hidden = true;
  try {
    let checked, legacy = false;
    try {
      checked = await folderRequest({device, path: project.path});
      // Earlier runners ignored the new request field and returned project parents.
      legacy = !checked.path && !checked.missing && ['none', 'pasta'].includes(checked.network);
    } catch (err) {
      // Fall back only when the runner explicitly lacks this endpoint, never on
      // authorization, invalid path, or transport errors.
      if (err.message !== 'runner does not support new folders' &&
          err.message !== 'Update the selected runner to create a project folder.') throw err;
      legacy = true;
    }
    if (seq !== folderSeq || !$('coder-dialog').querySelector('dialog').open) return;
    if (!legacy && (!checked?.path || (checked.missing && !checked.identity))) {
      throw new Error('The runner did not confirm that project directory.');
    }
    if (checked?.missing) {
      offerMissingFolder(checked, device, project.path);
      return;
    }
    if (!legacy) project.path = checked.path;
    const out = await call('raygent.coder_prepare', args);
    if (seq !== folderSeq || !$('coder-dialog').querySelector('dialog').open) return;
    $('coder-dialog').close();
    if (out.changed.includes('host')) {
      // The agent this page talks to changed: reload, then open the task from here.
      sessionStorage.setItem('raygent.coderDraft', JSON.stringify({ draft: out.draft, project, legacy }));
      location.hash = '';
      location.reload();
      return;
    }
    await loadSettings(false);
    enterCoder(out.draft, out, project, legacy);
  } catch (err) {
    if (seq !== folderSeq) return;
    $('cf-error').textContent = err?.message || String(err);
    $('cf-error').hidden = false;
    if (device !== (st.host || '')) loadSettings(false);
  } finally {
    if (seq === folderSeq) $('cf-open').disabled = false;
  }
});

function enterCoder(draft, out, project, legacy = false) {
  startNew('coder');
  state.coderProject = project;
  projectDraft(project, out?.device_name || state.settings?.host_name || state.status?.node || 'this runner');
  $text.value = draft || '';
  autosize();
  keepDraft();
  renderHead();
  $text.focus();
  toast(legacy ? 'Update the selected runner to check or create typed folders. Nothing runs until you send.'
    : `Project selected on ${out?.device_name || 'this device'}. Nothing runs until you send.`);
}

// ---------- resizable panes ----------
// The history sidebar and the Canvas can be dragged wider or narrower on a desktop window (the
// phone layouts have no side-by-side panes). Pointer drag and the arrow keys both work (Shift
// for big steps, Home/End for the limits); the width is clamped so the chat and composer stay
// usable, and remembered per browser.
function resizer(id, { cssVar, key, min, max, keep, dflt, edge, other }) {
  const el = $(id);
  const total = () => innerWidth - (other?.() || 0);
  const apply = (w, save) => {
    w = clampPane(w, min, max, total(), keep);
    $app.style.setProperty(cssVar, w + 'px');
    el.setAttribute('aria-valuemin', String(min));
    el.setAttribute('aria-valuemax', String(Math.max(min, Math.min(max, total() - keep))));
    el.setAttribute('aria-valuenow', String(w));
    if (save) localStorage.setItem(key, String(w));
    return w;
  };
  const cur = () => parseFloat(getComputedStyle($app).getPropertyValue(cssVar)) || dflt;
  const saved = parseFloat(localStorage.getItem(key));
  if (Number.isFinite(saved)) apply(saved, false); else el.setAttribute('aria-valuenow', String(dflt));
  el.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    el.setPointerCapture(e.pointerId);
    el.classList.add('is-drag');
    const x0 = e.clientX, w0 = edge === 'left' ? el.parentElement.getBoundingClientRect().width : cur();
    const move = (m) => apply(w0 + (edge === 'left' ? x0 - m.clientX : m.clientX - x0), false);
    const up = () => { el.classList.remove('is-drag'); el.removeEventListener('pointermove', move); el.removeEventListener('pointerup', up); el.removeEventListener('pointercancel', up); apply(cur(), true); };
    el.addEventListener('pointermove', move); el.addEventListener('pointerup', up); el.addEventListener('pointercancel', up);
  });
  el.addEventListener('keydown', (e) => {
    const step = e.shiftKey ? 64 : 16;
    const grow = edge === 'left' ? 'ArrowLeft' : 'ArrowRight', shrink = edge === 'left' ? 'ArrowRight' : 'ArrowLeft';
    const w = parseFloat(el.getAttribute('aria-valuenow')) || dflt;
    if (e.key === grow) apply(w + step, true);
    else if (e.key === shrink) apply(w - step, true);
    else if (e.key === 'Home') apply(min, true);
    else if (e.key === 'End') apply(max, true);
    else if (e.key === 'Enter' || e.key === 'Escape') apply(dflt, true);
    else return;
    e.preventDefault();
  });
  addEventListener('resize', () => { const v = parseFloat(el.getAttribute('aria-valuenow')); if (v) apply(v, false); });
}
resizer('side-resizer', { cssVar: '--side-w', key: 'raygent.sidew', min: 200, max: 480, keep: 560, dflt: 272, edge: 'right' });
resizer('canvas-resizer', { cssVar: '--canvas-w', key: 'raygent.canvasw', min: 320, max: 900, keep: 460, dflt: 480, edge: 'left',
  other: () => ($app.dataset.side === 'closed' ? 0 : parseFloat(getComputedStyle($app).getPropertyValue('--side-w')) || 272) });

// Notification intents navigate only. They never answer an approval.
globalThis.raygentFocusPrompt = () => {
  // Never interrupt a live call, an approval dialog or an in-flight submission.
  if (dictating.active || voice.on || phoneCall || state.sending || document.querySelector('dialog[open]')) return false;
  closeSettings();
  if (!assistantPrompt) {
    startNew('chat');
    keepDraft();
    assistantPrompt = true;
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

// ---------- start ----------

listStream();
loadStatus().then((s) => {
  if (s && !s.remote) loadLearned();
  renderHead();
  if (s) {
    $('foot-node').textContent = s.node || 'Raygent';
    $('foot-model').textContent = s.remote || s.model_configured ? s.model : 'Set up a model';
    if (!s.model_configured && !s.remote) showStatus();
  }
});
{
  const pending = sessionStorage.getItem('raygent.coderDraft');
  if (pending) {
    sessionStorage.removeItem('raygent.coderDraft');
    try { const p = JSON.parse(pending); loadSettings(false).then(() => enterCoder(p.draft, { device_name: state.settings?.host_name }, p.project, p.legacy)); } catch {}
  }
}
restoreDraft(state.cur);
if (state.cur) open(state.cur); else { renderAll(true); renderSessions(); if (state.mode === 'coder') loadWorkspace(null); }

// A watch is read-only. Closing the sheet detaches from the host without ending the job.
{
  const field = (id) => $('native-' + id);
  let stream, selected = '', busy = false;
  const disable = () => { field('start').disabled = field('stop').disabled = true; };
  function watch(id = '') {
    stream?.close();
    disable();
    selected = id;
    field('output').textContent = '';
    field('list').replaceChildren();
    const host = field('host').value;
    field('project').disabled = field('runner').disabled = !!id;
    field('start').textContent = id ? 'Resume' : 'Start';
    field('status').textContent = host ? 'Connecting…' : 'Choose the host that owns the project.';
    if (!host) return;
    const es = stream = new EventSource('/api/coding?' + new URLSearchParams({host, id}));
    es.onmessage = (event) => {
      if (es !== stream) return;
      const v = JSON.parse(event.data), j = v.Detail;
      const active = ['active', 'blocked', 'stopping'].includes(j?.State);
      field('start').disabled = busy || !!id && (!j?.Native || active || j.State === 'interrupted');
      field('stop').disabled = busy || !active || j.State === 'stopping';
      field('status').textContent = field('host').selectedOptions[0].text + ' · ' + (j ? j.State + ' · ' + (j.Native || j.ID) : v.Jobs.length + ' sessions');
      render(field('list'), html`${v.Jobs.map((x) => html`<button type="button" class="mini" data-job="${x.ID}" aria-pressed="${id === x.ID}">${x.Project} · ${x.Runner} · ${x.State} · ${x.ID.slice(0, 8)}</button>`)}`);
      if (j) {
        field('project').value = j.Project;
        field('runner').value = j.Runner;
        field('output').textContent = j.Output;
      }
    };
    es.onerror = () => { if (es === stream) { disable(); field('status').textContent = 'Host offline or unavailable. Reconnecting without running anything.'; } };
    es.addEventListener('offline', es.onerror);
  }
  field('open').onclick = async () => {
    await loadSettings(false);
    const st = state.settings;
    if (!st) return;
    render(field('host'), html`<option value="">Choose a host</option>${!st.client_only ? html`<option value="local">This computer</option>` : ''}${(st.devices || []).map((d) => html`<option value="${d.id}">${d.name || d.id}${d.online ? '' : ' (offline)'}</option>`)}`);
    field('panel').show(); watch();
  };
  field('host').onchange = () => { field('prompt').value = field('project').value = ''; watch(); };
  field('new').onclick = () => { field('prompt').value = field('project').value = ''; watch(); };
  field('list').onclick = (e) => { const b = e.target.closest('[data-job]'); if (b) { field('prompt').value = ''; watch(b.dataset.job); } };
  field('panel').addEventListener('close', () => { stream?.close(); stream = null; });
  async function control(op) {
    if (busy || !field('host').value) return;
    const old = stream;
    const args = {op, host:field('host').value, id:selected};
    if (op !== 'stop') {
      if (!confirm(op + ' ' + field('runner').value + ' on ' + field('host').selectedOptions[0].text + ' in ' + field('project').value + '? This uses native quota.')) return;
      Object.assign(args, {prompt:field('prompt').value, project:field('project').value, runner:field('runner').value,
        token:Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2,'0')).join('')});
    }
    busy = true; disable();
    try {
      const out = await call('raygent.coding', args);
      if (old === stream) { field('prompt').value = ''; watch(out.Detail.ID); }
    } catch (e) {
      if (old === stream) field('status').textContent = (e.message || 'Request unconfirmed') + ' · Reopen and check the session list before retrying.';
    } finally { busy = false; }
  }
  field('form').onsubmit = (e) => { e.preventDefault(); if (!field('start').disabled) control(selected ? 'resume' : 'start'); };
  field('stop').onclick = () => control('stop');
}
