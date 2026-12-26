// History: the list of chats and coding tasks, and the drawer it becomes on a phone.
import { closeCanvas } from '/canvas.js';
import { follow, keepDraft, open, renderAll, renderHead, restoreDraft } from '/chat.js';
import { listTime, modeOf } from '/lib.js';
import { libraryTick, loadLibrary } from '/library.js';
import { $menu, showMenu } from '/menus.js';
import { loadSettings } from '/settings.js';
import { html, render } from '/sol.js';
import { $, $app, $sessions, $text, allSessions, state } from '/state.js';
import { dictating, endCall, voice } from '/voice.js';
import { loadWorkspace } from '/workspace.js';

// ---------- chats ----------

export function renderSessions() {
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
export function startNew(mode = 'chat') {
  dictating.discard();
  if (state.assistantPrompt) {
    keepDraft();
    state.assistantPrompt = false;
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
// ---------- history: a sidebar on wide screens, a drawer on phones ----------

export const PHONE = matchMedia('(max-width: 760px)');
$app.dataset.side = localStorage.getItem('raygent.side') || 'open';
export function setSide(v) { $app.dataset.side = v; localStorage.setItem('raygent.side', v); }
export const drawerOpen = () => $app.dataset.drawer === 'open';
export function openDrawer() {
  if (!PHONE.matches) { setSide('open'); return; }
  dictating.discard();
  $app.dataset.drawer = 'open';
  $('scrim').hidden = false;
  $('side-open').setAttribute('aria-expanded', 'true');
  $('side').querySelector('#new')?.focus({ preventScroll: true });
}
export function closeDrawer(refocus = true) {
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

export function seeSchedule() {
  if (!state.deliveredSchedule || state.deliveredSchedule.id !== state.cur || document.hidden || $('chat').hidden) return;
  localStorage.setItem('raygent.seen.' + state.cur, state.deliveredSchedule.notice);
  state.deliveredSchedule = null;
  renderSessions();
}
document.addEventListener('visibilitychange', seeSchedule);
export function listStream() {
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
