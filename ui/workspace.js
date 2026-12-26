// The Coder workspace: branch, changed files and diffs. Read only.
import { $cbody, renderCanvas, showCanvas } from '/canvas.js';
import { renderHead } from '/chat.js';
import { toast } from '/kit/kit.js';
import { changeGroups, diffLines, handoff, patchOf, statusWord, taskChangeCount } from '/lib.js';
import { call, html, render } from '/sol.js';
import { $, state } from '/state.js';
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
export function branchChip() {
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
export function handoffHTML() {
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
export async function openChanges(path = null) {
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
export function renderChanges() {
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
