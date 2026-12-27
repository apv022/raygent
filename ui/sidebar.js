// History: the list of chats and coding tasks, and the drawer it becomes on a phone.
import { closeCanvas } from '/canvas.js';
import { patch } from '/dom.js';
import { follow, keepDraft, open, renderAll, renderHead, restoreDraft } from '/chat.js';
import { listTime, modeOf, needsYou } from '/lib.js';
import { libraryTick, loadLibrary } from '/library.js';
import { $menu, showMenu } from '/menus.js';
import { loadSettings } from '/settings.js';
import { page, showPage } from '/pages.js';
import { draw as drawSchedules } from '/schedules.js';
import { syncProcs } from '/processes.js';
import { html } from '/sol.js';
import { renderTimeline } from '/timeline.js';
import { $, $app, $sessions, $text, allSessions, state } from '/state.js';
import { dictating, endCall, voice } from '/voice.js';
import { loadWorkspace } from '/workspace.js';

// ---------- chats ----------

const DAY = 86400000;
const midnight = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

/** groupSessions puts the list in the order it is read: what needs the owner, what runs, then by day; Coder by project. */
export function groupSessions(list, filter = 'all', now = new Date()) {
  const out = new Map(), today = midnight(now);
  const add = (k, s) => { if (!out.has(k)) out.set(k, []); out.get(k).push(s); };
  for (const s of list) {
    if (needsYou(s)) add('Needs you', s);
  }
  for (const s of list) {
    if (needsYou(s)) continue;
    if (s.state === 'running') add('Running', s);
    else if (s.state === 'paused') add('Paused', s);
  }
  for (const s of list) {
    if (needsYou(s) || ['running', 'paused'].includes(s.state)) continue;
    if (filter === 'coder') { add(s.project ? s.project.replace(/\/+$/, '').split('/').pop() : 'No project', s); continue; }
    const t = Date.parse(s.updated || 0), days = Math.round((today - midnight(new Date(t))) / DAY);
    add(days <= 0 ? 'Today' : days === 1 ? 'Yesterday' : days < 7 ? 'This week' : days < 31 ? 'This month' : 'Earlier', s);
  }
  return [...out].map(([label, items]) => ({ label, items }));
}

const TITLES = { failed: 'The last task failed', paused: 'Paused', confirming: 'Waiting for you', running: 'Working' };
function rowHTML(s) {
  const unread = s.schedule_notice && localStorage.getItem('raygent.seen.'+s.id)!==s.schedule_notice;
  const mark = s.state === 'running' ? html`<span class="spin" aria-label="Working"></span>` : needsYou(s) ? html`<span class="dot dot-wait" aria-label="Waiting for you"></span>`
    : s.state === 'paused' ? html`<span class="dot dot-pause" aria-label="Paused"></span>` : s.state === 'failed' ? html`<span class="dot dot-bad" aria-label="The last task failed"></span>` : unread ? html`<span class="dot dot-new" aria-label="New result"></span>` : '';
  const b = s.plan?.batch, end = s.state === 'running' && b ? `${Math.floor((b.done / (b.total || 1)) * 100)}%` : listTime(s.updated);
  return html`<div class="sess st-${s.state}" role="listitem" data-key="${s.id}" aria-current="${s.id === state.cur ? 'page' : 'false'}">
    ${state.renaming === s.id
      ? html`<input class="rename" data-rename="${s.id}" value="${s.title || ''}" aria-label="Title">`
      : html`<button type="button" class="sess-open" data-id="${s.id}" title="${[s.title, TITLES[s.state], s.owner, s.project, s.library && 'in your library'].filter(Boolean).join(' · ')}">${mark}<span class="sess-title">${s.title || 'Untitled'}</span>
        ${unread ? html`<span class="sess-mode">Unread</span>` : ''}
        ${modeOf(s) === 'coder' && state.filter !== 'coder' ? html`<span class="sess-mode">Coder</span>` : ''}
        ${s.library ? html`<span class="sess-mode" title="Read from your chat library">Library</span>` : ''}
        <span class="sess-time">${end}</span></button>
        <button type="button" class="sess-more" data-menu="${s.id}" aria-label="More for ${s.title || 'this chat'}" aria-haspopup="menu"><sol-icon name="more"></sol-icon></button>`}
  </div>`;
}

export function renderSessions() {
  const q = state.q.trim().toLowerCase();
  const every = allSessions();
  const nArchived = every.filter((s) => s.archived).length;
  if (!nArchived) state.showArchived = false;
  const shown = every.filter((s) => !!s.archived === state.showArchived && (state.filter === 'all' || modeOf(s) === state.filter));
  const list = q ? shown.filter((s) => `${s.title || ''} ${s.project || ''}`.toLowerCase().includes(q)) : shown;
  const toggle = nArchived ? html`<button type="button" class="side-archived" data-show-archived data-key="archived">
      <sol-icon name="${state.showArchived ? 'back' : 'folder'}"></sol-icon>${state.showArchived ? 'Back to recent' : `Archived (${nArchived})`}</button>` : '';
  $('recent-label').textContent = state.showArchived ? 'Archived' : 'Recent';
  for (const b of $('side-filter').children) b.setAttribute('aria-pressed', String(b.dataset.filter === state.filter));
  $('native-open').hidden = state.filter !== 'coder';
  const err = state.sessionsErr;
  const word = err?.kind === 'denied' ? 'Not allowed' : 'Device unavailable';
  const fix = err?.kind === 'denied' && globalThis.RaygentAndroid ? html`<button type="button" class="mini" data-sol-reconnect>Reconnect to Sol</button>` : '';
  const note = err ? html`<div class="side-error" role="alert" data-kind="${err.kind}"><strong>${word}</strong>
      <p>${err.message}${list.length ? ' Showing your chat library.' : ''}</p>${fix}</div>`
    : state.lib.stale ? html`<p class="side-empty" role="status">Showing the last copy of your library${state.lib.error ? ': ' + state.lib.error : ''}.</p>` : '';
  patch($sessions, html`<div data-key="note">${note}</div>
    ${!list.length && !err ? html`<p class="side-empty" data-key="none">${q ? 'Nothing matches.' : !state.sessionsLoaded ? 'Loading…' : state.filter === 'coder' ? 'Coding tasks show up here, by project.' : 'Your chats and coding tasks show up here.'}</p>` : ''}
    ${state.showArchived ? html`<div class="sess-group" data-key="g-arch"><p class="side-label">Archived</p>${list.map(rowHTML)}</div>`
      : groupSessions(list, state.filter).map((g) => html`<div class="sess-group" data-key="g-${g.label}"><p class="side-label">${g.label}</p>${g.items.map(rowHTML)}</div>`)}${toggle}`);
  const r = $sessions.querySelector('[data-rename]');
  if (r && document.activeElement !== r) { r.focus(); r.select(); }
  const waiting = state.sessions.filter((s) => !s.archived && needsYou(s)).length;
  document.title = waiting ? `(${waiting}) Raygent` : 'Raygent';
}

$('side-filter').addEventListener('click', (e) => {
  const b = e.target.closest('[data-filter]');
  if (!b) return;
  state.filter = b.dataset.filter;
  state.showArchived = false;
  renderSessions();
});

// startNew opens an empty session in mode: Chat for New chat, Coder only from the handoff.
export function startNew(mode = 'chat') {
  dictating.discard();
  if (state.assistantPrompt) {
    keepDraft();
    state.assistantPrompt = false;
    restoreDraft(null);
  }
  if (voice.on) endCall();
  showPage('chat');
  state.mode = mode;
  state.coderProject = null;
  state.draftPlace = null;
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
    syncProcs(state.sessions);
    state.sessionsErr = null;
    state.sessionsLoaded = true;
    libraryTick('ok');
    // The runner has this chat after all (it came online): follow it there, not from the library.
    if (state.libChat && state.sessions.some((s) => s.id === state.cur)) follow(state.cur);
    renderSessions();
    renderHead();
    if (!state.cur && page() === 'chat') renderTimeline(false);
    if (page() === 'schedules') drawSchedules(); // a row says what its chat may do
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
