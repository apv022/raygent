// Small popup menus: a chat's ⋯ and the composer's +, with rename, archive and delete.
import { attachArtifact, openCanvas, showArtsMenu } from '/canvas.js';
import { current, open, renderHead } from '/chat.js';
import { linkedCoder, openCoderDialog, reviewCoder } from '/coder.js';
import { openDrive } from '/drive.js';
import { toast } from '/kit/kit.js';
import { modeOf } from '/lib.js';
import { loadLibrary } from '/library.js';
import { makeSkill } from '/memory.js';
import { openDrawer, renderSessions, setSide } from '/sidebar.js';
import { call, html, raw, render } from '/sol.js';
import { $, $sessions, $who, allSessions, fail, removedLib, startingCoders, state } from '/state.js';
import { openChanges } from '/workspace.js';

// ---------- menus: a chat's ⋯, the composer's +, artifacts ----------
// One popup menu at a time. Items are { act, icon, label, danger, disabled }; a choice runs
// menuAct(act, ctx). Arrow keys move, Escape closes and gives focus back to the opener.

export const $menu = $('menu');
export let menuFor = null, menuCtx = null, menuAnchor = null;
export function popMenu(anchor, items, ctx = null, { above = false } = {}) {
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

export function hideMenu(refocus = false) {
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
export function showMenu(anchor, id) {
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
    case 'window': $('file-in').dispatchEvent(new Event('window-shot')); break;
    case 'attach': $('file-in').click(); break;
    case 'use-art': showArtsMenu($('plus'), { attach: true }); break;
    case 'attach-art': attachArtifact(arg); break;
    case 'new-coder': openCoderDialog({}); break;
    case 'native': $('native-open').click(); break;
    case 'art-drive': $('canvas-drive').click(); break;
    case 'art-copy': $('canvas-copy').click(); break;
    case 'art-download': $('canvas-download').click(); break;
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
