// The Coder workspace: branch, changed files and diffs. Read only.
import { $cbody, renderCanvas, showCanvas } from '/canvas.js';
import { renderHead } from '/chat.js';
import { diffHTML, parseDiff } from '/diff.js';
import { patch } from '/dom.js';
import { toast } from '/kit/kit.js';
import { changeGroups, handoff, patchOf, statusWord } from '/lib.js';
import { call, html, raw, render } from '/sol.js';
import { $, isOpen, state } from '/state.js';
import { renderTimeline } from '/timeline.js';

// ---------- the Coder workspace: branch, changes and diffs ----------
// Everything here only reads the folder (raygent.workspace, raygent.workspace_diff), on whichever
// device runs the session. Raygent never commits, discards or pushes from this view.

let wsGen = 0;
export async function loadWorkspace(id) {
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
export function wsSoon(id) {
  clearTimeout(wsTimer);
  wsTimer = setTimeout(() => { if (state.cur === id) loadWorkspace(id); }, 400);
}

// handoffHTML is the end-of-run summary under the last Coder turn: what the folder shows now,
// compared with how the task found it.
export function handoffHTML() {
  if (!state.cur || state.tl.lastSeq === 0) return '';
  const h = handoff(state.ws);
  if (!h) return '';
  const n = h.files.length;
  return html`<details class="handoff" data-key="handoff" ${isOpen('handoff')}>
    <summary><sol-icon name="folder"></sol-icon><span><strong>${n ? `${n} ${n === 1 ? 'file' : 'files'} changed` : 'No files changed'}</strong>${state.ws.branch ? html`<span class="outcome-x">${state.ws.branch}</span>` : ''}</span><span class="tc-c"></span>
      ${n ? html`<button type="button" class="mini" data-changes>Review</button>` : ''}</summary>
    <p class="why">${h.lines.join(' ')}</p>
    ${n ? html`<ul class="handoff-files">${h.files.slice(0, 8).map((f) => html`<li><button type="button" class="linkish" data-diff="${f.path}"><code>${f.path}</code></button> <span class="why">${statusWord(f.status)}</span></li>`)}
      ${n > 8 ? html`<li class="why">and ${n - 8} more</li>` : ''}</ul>` : ''}
  </details>`;
}

export async function openChanges(path = null) {
  if (!state.canvas?.changes) state.canvas = { changes: true, path: null, diff: null };
  showCanvas();
  if (!state.ws) await loadWorkspace(state.cur);
  const g = changeGroups(state.ws || { files: [] });
  path ||= (g.task[0] || g.both[0] || g.all[0])?.path; // start with the task's own first file
  if (path) await showDiff(path);
  else renderCanvas();
  renderTimeline(false);
  $('canvas').focus({ preventScroll: true });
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

export function renderChanges() {
  $('canvas-browser').hidden = $('canvas-links').hidden = $('canvas-tabs').hidden = true;
  const c = state.canvas, ws = state.ws;
  $('canvas-title').textContent = 'Changes';
  $('canvas-kind').textContent = ws?.branch || 'Coder';
  for (const id of ['canvas-rev', 'canvas-restore', 'canvas-source', 'canvas-more', 'canvas-use']) $(id).hidden = true;
  if (!ws) { render($cbody, html`<p class="quiet-line art-note">Loading…</p>`); return; }
  if (ws.error || !ws.repo) {
    render($cbody, html`<p class="notice t-warn art-note">${ws.error || ws.note || 'No repository here.'}</p>`);
    return;
  }
  const g = changeGroups(ws);
  const d = c.diff;
  const diff = () => html`<div class="diff-view" aria-label="Diff of ${c.path}">
      ${d.loading ? html`<p class="quiet-line">Loading…</p>`
        : d.error ? html`<p class="notice t-warn">${d.error}</p>`
        : d.binary ? html`<p class="why">Binary file; there's no text diff to show.</p>`
        : !d.text ? html`<p class="why">No text changes.</p>`
        : html`${d.origin === 'both' ? html`<p class="why">You had changes here before the task; this shows everything since the last commit.</p>` : ''}
          ${raw(diffHTML(parseDiff(d.text).flatMap((f) => f.rows), 2000))}
          ${d.truncated ? html`<p class="why">Cut here because it is long.</p>` : ''}`}</div>`;
  patch($cbody, html`<div class="changes" data-key="changes">
    <p class="changes-where"><code>${ws.repo}</code>${ws.head ? html`<span class="why">${ws.head.slice(0, 7)}</span>` : ''}<span class="grow"></span>
      ${g.task.length ? html`<button type="button" class="mini" data-ws-patch title="Copy this task's changes as one patch">Copy patch</button>` : ''}
      <button type="button" class="icon-btn" data-ws-refresh aria-label="Refresh"><sol-icon name="refresh"></sol-icon></button></p>
    ${ws.since?.unreadable ? html`<p class="why">This task has no recorded starting point, so earlier changes are mixed in.</p>` : ''}
    ${ws.files.length ? '' : html`<p class="quiet-line">No changes since the last commit.</p>`}
    ${ORIGIN_GROUPS.filter(([k]) => g[k].length).map(([k, label]) => html`<h3 class="changes-group" data-key="h-${k}">${label} <span class="why">${g[k].length}</span></h3>
      <ul class="changes-list" data-key="l-${k}">${g[k].map((f) => html`<li data-key="f-${f.path}"><button type="button" class="change ${c.path === f.path ? 'is-open' : ''}" data-diff="${f.path}" aria-expanded="${c.path === f.path ? 'true' : 'false'}">
        <span class="change-st st-${f.status}">${statusWord(f.status)}</span><code class="change-path">${f.path}</code>${f.from ? html`<span class="why">from ${f.from}</span>` : ''}
        ${c.path === f.path && d && (d.added || d.removed) ? html`<span class="diff-n"><span class="t-add">+${d.added}</span> <span class="t-stop">−${d.removed}</span></span>` : ''}<span class="tc-c"></span></button>${c.path === f.path && d ? diff() : ''}</li>`)}</ul>`)}
    ${ws.more ? html`<p class="why">Only the first ${ws.files.length} changes are listed.</p>` : ''}
    ${ws.since?.cleaned?.length ? html`<p class="why">Back to the last commit since the task started: ${ws.since.cleaned.join(', ')}</p>` : ''}
    <p class="why">Raygent doesn't commit, discard or push from here.</p>
  </div>`);
}

document.addEventListener('click', (e) => {
  const ch = e.target.closest('[data-changes]');
  if (ch) { e.preventDefault(); openChanges(); return; }
  const df = e.target.closest('[data-diff]');
  if (df) {
    if (!state.canvas?.changes) openChanges(df.dataset.diff);
    else if (state.canvas.path === df.dataset.diff) { state.canvas.path = state.canvas.diff = null; renderCanvas(); }
    else showDiff(df.dataset.diff);
    return;
  }
  if (e.target.closest('[data-ws-refresh]')) loadWorkspace(state.cur);
  if (e.target.closest('[data-ws-patch]')) copyPatch();
});
