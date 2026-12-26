// Background and interactive processes: what runs in which chat, and one process in the side
// pane with its live output, input, interrupt and stop. The same pane shows a tool call's full
// log. The runner owns the processes; closing the pane never ends one.
import { ansi, tailOf } from '/ansi.js';
import { processes, toolLog } from '/api-live.js';
import { showCanvas } from '/canvas.js';
import { renderHead } from '/chat.js';
import { toast } from '/kit/kit.js';
import { fileSize, fmtClock, fmtSpan } from '/lib.js';
import { html, raw, render } from '/sol.js';
import { $, fail, state } from '/state.js';

const known = new Map(); // "<session>/<id>" -> process
let supported = true;

/** allProcs are the processes last heard of, in every chat, newest first. */
export const allProcs = () => [...known.values()].sort((a, b) => Date.parse(b.started) - Date.parse(a.started));

export function sawProcess(session, p) {
  if (!p?.id) return;
  known.set(session + '/' + p.id, { ...p, session });
  if (state.canvas?.proc?.id === p.id && state.canvas.proc.session === session) renderPane();
}

/** syncProcs takes the live processes each listed session reports. */
export function syncProcs(sessions) {
  for (const s of sessions) {
    if (!Array.isArray(s.processes) && !known.size) continue;
    const live = new Set((s.processes || []).map((p) => p.id));
    for (const p of s.processes || []) known.set(s.id + '/' + p.id, { ...p, session: s.id });
    for (const [k, p] of known) if (p.session === s.id && p.state === 'running' && !live.has(p.id)) known.set(k, { ...p, state: 'exited' });
  }
}

export async function loadProcs() {
  if (!supported) return;
  try {
    const list = await processes.list();
    known.clear();
    for (const p of list) known.set(p.session + '/' + p.id, p);
    renderHead();
  } catch (e) { if (e.missing) supported = false; }
}

/** procState says how a process stands: "Running 4:12", "Ended, exit 0". */
export function procState(p) {
  if (p.state === 'running') return html`Running <time data-since="${p.started}">${fmtClock(Date.now() - Date.parse(p.started))}</time>`;
  const took = p.ended && Date.parse(p.ended) > 0 ? ` after ${fmtSpan(Date.parse(p.ended) - Date.parse(p.started))}` : '';
  return html`${{ killed: 'Stopped', lost: 'Lost when the runner restarted' }[p.state] || 'Ended'}${p.exit_code != null && p.state !== 'killed' ? `, exit ${p.exit_code}` : ''}${took}`;
}

// ---------- the pane ----------

const KEEP = 400000; // characters of output kept in the page
let timer = 0;

function openPane(c) {
  clearTimeout(timer);
  state.canvas = { ...c, text: '', from: 0, next: null, size: 0, error: '', busy: false };
  showCanvas();
  $('canvas-body').replaceChildren();
  renderPane();
  poll();
  $('canvas').focus({ preventScroll: true });
}

export function openProcess(session, id) {
  const p = known.get(session + '/' + id) || { id, session, command: id, state: 'running', started: new Date().toISOString() };
  openPane({ proc: p });
}

/** openLog shows the whole saved output of one tool call. */
export function openLog(session, call, title, running = false) { openPane({ log: { session, call, title, running } }); }

const paneOf = () => (state.canvas?.proc || state.canvas?.log ? state.canvas : null);

async function poll() {
  const c = paneOf();
  if (!c) return;
  const p = c.proc;
  try {
    const first = c.next === null;
    const r = p ? await processes.read(p.session, p.id, first ? -65536 : c.next) : await toolLog(c.log.session, c.log.call, first ? -65536 : c.next);
    if (paneOf() !== c) return;
    if (first) c.from = r.from || 0;
    if (r.text) c.text = tailOf(c.text + r.text, KEEP);
    c.next = r.next ?? c.next ?? 0;
    c.size = r.size || c.next;
    c.error = '';
    const now = r.processes?.[0];
    if (p && now) { Object.assign(p, now); known.set(p.session + '/' + p.id, p); }
  } catch (e) {
    if (paneOf() !== c) return;
    c.error = e.message;
    if (e.missing) { renderPane(); return; }
  }
  renderPane();
  const live = p ? p.state === 'running' : c.log.running && state.tl.running;
  if (live || (c.next < c.size)) timer = setTimeout(poll, c.next < c.size ? 0 : document.hidden ? 4000 : 700);
}

async function earlier() {
  const c = paneOf();
  if (!c || !c.from) return;
  const to = c.from, at = Math.max(0, to - 131072), p = c.proc;
  try {
    const r = p ? await processes.read(p.session, p.id, at, to - at) : await toolLog(c.log.session, c.log.call, at, to - at);
    if (paneOf() !== c) return;
    c.text = r.text.slice(0, to - at) + c.text;
    c.from = at;
    const out = $('canvas-body').querySelector('.pane-out'), h = out.scrollHeight;
    renderPane();
    out.scrollTop += out.scrollHeight - h;
  } catch (e) { fail(e); }
}

export function renderPane() {
  const c = paneOf();
  if (!c) return;
  for (const id of ['canvas-rev', 'canvas-restore', 'canvas-source', 'canvas-use', 'canvas-more', 'canvas-browser', 'canvas-links', 'canvas-tabs', 'canvas-saved']) $(id).hidden = true;
  const p = c.proc, running = p?.state === 'running', body = $('canvas-body');
  $('canvas-title').textContent = p ? p.command : c.log.title;
  $('canvas-kind').textContent = p ? (p.pty ? 'Terminal' : 'Process') : 'Log';
  if (!body.querySelector('.pane')) {
    render(body, html`<div class="pane">
      <div class="pane-bar"><span class="pane-state" role="status"></span><span class="grow"></span>
        <button type="button" class="mini" data-pane="interrupt" title="Send Ctrl+C">Interrupt</button>
        <button type="button" class="mini mini-no" data-pane="stop">Stop</button>
        <button type="button" class="icon-btn" data-pane="copy" aria-label="Copy the output"><sol-icon name="copy"></sol-icon></button></div>
      <button type="button" class="linkish pane-more" data-pane="earlier" hidden>Show earlier output</button>
      <pre class="term pane-out" tabindex="0" aria-label="Output"></pre>
      <form class="pane-in" autocomplete="off" hidden><span class="pane-keys"></span><input name="line" aria-label="Type into the process" placeholder="Type and press Enter" spellcheck="false" autocapitalize="none" enterkeyhint="send"><button type="submit" class="mini mini-go">Send</button></form></div>`);
    render(body.querySelector('.pane-keys'), html`${[['Tab', '\t', 'Tab'], ['↑', '\x1b[A', 'Up'], ['Esc', '\x1b', 'Escape'], ['^D', '\x04', 'Control D']].map(([t, k, n]) => html`<button type="button" class="key" data-key-in="${encodeURIComponent(k)}" aria-label="${n}">${t}</button>`)}`);
  }
  const $s = body.querySelector('.pane-state');
  render($s, c.error ? html`<span class="t-err">${c.error}</span>` : p ? html`<span class="dot ${running ? 'dot-ok' : p.exit_code ? 'dot-bad' : ''}" aria-hidden="true"></span>${procState(p)}` : html`${fileSize(c.size)}${c.log.running && state.tl.running ? ' so far' : ''}`);
  for (const b of body.querySelectorAll('[data-pane="interrupt"], [data-pane="stop"]')) b.hidden = !running;
  body.querySelector('.pane-in').hidden = !(running && p.pty);
  body.querySelector('.pane-more').hidden = !c.from;
  const out = body.querySelector('.pane-out');
  if (out._text === c.text) return;
  out._text = c.text;
  const end = out.scrollHeight - out.scrollTop - out.clientHeight < 30 || !out.childNodes.length;
  render(out, html`${raw(ansi(c.text).html)}`);
  if (end) out.scrollTop = out.scrollHeight;
}

async function send(text) {
  const p = paneOf()?.proc;
  if (!p) return;
  try { await processes.input(p.session, p.id, text); clearTimeout(timer); poll(); } catch (e) { fail(e); }
}

$('canvas-body').addEventListener('submit', (e) => {
  if (!e.target.matches('.pane-in')) return;
  e.preventDefault();
  const i = e.target.elements.line, v = i.value;
  i.value = '';
  send(v + '\r');
});
$('canvas-body').addEventListener('keydown', (e) => {
  if (!e.target.matches?.('.pane-in input')) return;
  if (e.ctrlKey && e.key.toLowerCase() === 'c' && e.target.selectionStart === e.target.selectionEnd) { e.preventDefault(); act('interrupt'); }
  if (e.key === 'ArrowUp' && !e.target.value) { e.preventDefault(); send('\x1b[A'); }
});
$('canvas-body').addEventListener('click', (e) => {
  const k = e.target.closest('[data-key-in]');
  if (k) { send(decodeURIComponent(k.dataset.keyIn)); return; }
  const b = e.target.closest('[data-pane]');
  if (b) act(b.dataset.pane);
});

async function act(what) {
  const c = paneOf();
  if (!c) return;
  if (what === 'earlier') { earlier(); return; }
  if (what === 'copy') {
    try { await navigator.clipboard.writeText(ansi(c.text).text); toast('Copied.'); } catch { toast('Copy is not available here', { kind: 'error' }); }
    return;
  }
  try {
    const v = await processes[what](c.proc.session, c.proc.id);
    const now = v.processes?.find((x) => x.id === c.proc.id);
    if (now) Object.assign(c.proc, now);
    clearTimeout(timer);
    poll();
    renderHead();
  } catch (e) { fail(e); }
}

/** stopPane is called when the side pane closes or shows something else. */
export function stopPane() { clearTimeout(timer); }
