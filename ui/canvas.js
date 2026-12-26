// Artifacts and the canvas beside (or above) the chat.
import { frame, keepDraft, renderHead } from '/chat.js';
import { bytes, renderFiles } from '/files.js';
import { toast } from '/kit/kit.js';
import { artifactFileName, markdown, webLinks } from '/lib.js';
import { $menu, hideMenu, popMenu } from '/menus.js';
import { $mm } from '/models.js';
import { renderPane, stopPane } from '/processes.js';
import { drawerOpen } from '/sidebar.js';
import { call, html, raw, render } from '/sol.js';
import { $, $app, $scroll, $text, enc, fail, state } from '/state.js';
import { renderTimeline } from '/timeline.js';
import { renderChanges } from '/workspace.js';

// ---------- artifacts and the canvas ----------
// An artifact is a typed, saved document attached to a turn; the canvas previews a saved
// revision. HTML runs only in a sandboxed frame served with its own CSP (opaque origin, no
// network, no forms, no pop-ups, no app APIs). The Android app injects its bridge into every
// frame, so there HTML is shown as source with a download, never run.

const ANDROID = !!globalThis.RaygentAndroid;
export const $canvas = $('canvas'), $cbody = $('canvas-body');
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
export async function loadArts(id) {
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

export function artifactCard(ref) {
  const open = state.canvas && state.canvas.id === ref.id;
  return html`<div class="art-card ${open ? 'is-open' : ''}">
    <span class="art-icon" aria-hidden="true"><sol-icon name="${ref.kind === 'html' ? 'grid' : 'file'}"></sol-icon></span>
    <span class="art-text"><span class="art-title">${ref.title || 'Untitled'}</span>
      <span class="why">${ref.kind === 'html' ? 'Interactive page' : 'Document'} · version ${ref.rev}</span></span>
    <button type="button" class="mini" data-art-open="${ref.id}">${open ? 'Showing' : 'Open'}</button>
  </div>`;
}

let canvasRequest = 0;
export async function openCanvas(id, rev = 0) {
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
  $canvas.focus({ preventScroll: true });
}

// showCanvas opens the canvas: beside the chat on wide screens, docked above the composer on
// narrow ones (full height first; the size button shares the room with the conversation).
const WIDE = matchMedia('(min-width: 1100px)');
export function showCanvas() {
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
  if (!c || !c.meta) return;
  let t = state.tabs.find((x) => x.id === c.id);
  if (!t) { t = { id: c.id }; state.tabs.push(t); }
  Object.assign(t, { rev: c.rev, title: c.meta.title || 'Untitled', kind: c.meta.kind, source: c.source });
  renderTabs();
}

function renderTabs() {
  const el = $('canvas-tabs');
  el.hidden = state.tabs.length < 2;
  if (el.hidden) { render(el, html``); return; }
  const cur = state.canvas?.meta ? state.canvas.id : null;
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

export function closeCanvas() {
  canvasRequest++;
  if (!state.canvas) return;
  state.tabs = [];
  renderTabs();
  render($('canvas-links'), html``);
  $('canvas-links').hidden = true;
  stopPane();
  state.canvas = null;
  $canvas.hidden = true;
  delete $app.dataset.canvas;
  delete $app.dataset.canvasSize;
  render($cbody, html``); // unloads the frame, which stops its scripts
  previewLive = null;
  renderTimeline(false);
}

export function renderCanvas() {
  const c = state.canvas;
  if (!c) return;
  $('canvas-saved').hidden = true;
  if (c.changes) { renderChanges(); return; }
  if (c.proc || c.log) { renderPane(); return; }
  for (const id of ['canvas-rev', 'canvas-source', 'canvas-use', 'canvas-more']) $(id).hidden = false;
  const m = c.meta, html_ = m.kind === 'html';
  $('canvas-title').textContent = m.title || 'Untitled';
  $('canvas-kind').textContent = html_ ? 'HTML' : 'Markdown';
  render($('canvas-rev'), html`${[...m.revs].reverse().map((r) => html`<option value="${r.n}" ${r.n === c.rev ? raw('selected') : ''}>v${r.n}${r.n === m.rev && m.revs.length > 1 ? ' (latest)' : ''}${r.note && r.note !== 'created' ? ` · ${r.note}` : ''}</option>`)}`);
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
  if (!c?.meta || c.meta.kind !== 'html' || !ANDROID) return;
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
  if (!c || !c.meta) return;
  const blob = new Blob([c.content], { type: c.meta.kind === 'html' ? 'text/html' : 'text/markdown' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = artifactFileName(c.meta.title, c.meta.kind);
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
}

$('canvas-close').addEventListener('click', closeCanvas);
$('canvas-more').addEventListener('click', (e) => {
  e.stopPropagation();
  popMenu($('canvas-more'), [{ act: 'art-drive', icon: 'folder', label: 'Save to Drive' }, { act: 'art-copy', icon: 'copy', label: 'Duplicate' }, { act: 'art-download', icon: 'download', label: 'Download' }]);
});
$('canvas-download').addEventListener('click', downloadArtifact);
$('canvas-source').addEventListener('click', () => { if (state.canvas?.meta) { state.canvas.source = !state.canvas.source; renderCanvas(); } });
$('canvas-rev').addEventListener('change', (e) => { if (state.canvas?.meta) openCanvas(state.canvas.id, +e.target.value); });
$('canvas-restore').addEventListener('click', async () => {
  const c = state.canvas;
  if (!c || !c.meta) return;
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
  if (!c || !c.meta) return;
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
  if (!c || !c.meta) return;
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
  if (!c || !c.meta) return;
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
  if (e.key === 'Escape' && state.canvas && $menu.hidden && $mm.hidden && !drawerOpen() && !document.querySelector('dialog[open]')) closeCanvas();
});

// showArtsMenu lists this chat's artifacts: to open one, or (from the +) to attach one to the
// next message, exactly as Use in chat does.
export function showArtsMenu(anchor, { attach = false } = {}) {
  const items = [...state.arts].reverse().map((a) => ({ act: attach ? 'attach-art' : 'art', arg: a.id, icon: a.kind === 'html' ? 'grid' : 'file', label: a.title || 'Untitled' }));
  if (items.length) popMenu(anchor, items, null, { above: attach });
}

export async function attachArtifact(id) {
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
