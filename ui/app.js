// Raygent UI. Everything it does is an action (sol.call) or a read-only event stream the app
// serves for the UI (/api/sessions/...). Every value that came from data reaches the DOM through
// html`` (escaped); model text goes through markdown(), which escapes before it formats.
import { call, html, raw, render } from '/sol.js';
import { toast } from '/kit/kit.js';
import {
  Timeline, markdown, listTime, clock, fmtMillis, usageLine, prettyArgs, callSummary,
  stateLabel, stateClass, ANSWERS, answerLabel, sendsOnKey,
} from '/lib.js';

const $ = (id) => document.getElementById(id);
const $app = $('app'), $sessions = $('sessions'), $timeline = $('timeline'), $scroll = $('scroll');
const $who = $('who'), $text = $('text'), $cancel = $('cancel'), $notes = $('notes');

const state = {
  sessions: [],
  cur: decodeURIComponent(location.hash.slice(1)) || null, // session id; null = a new session
  tl: new Timeline(),
  gen: 0, // bumps whenever the followed session changes, so late callbacks can tell
  es: null,
  retry: 0,
  online: true,
  open: new Set(), // keys of expanded cards
  busy: new Set(), // confirmation ids being answered
  status: null,
  sending: false,
};

const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
const enc = encodeURIComponent;
const info = () => state.sessions.find((s) => s.id === state.cur) || null;

// ---------- session list ----------

function renderSessions() {
  if (!state.sessions.length) {
    render($sessions, html`<div class="empty small"><p>No sessions yet. Start one with the + button.</p></div>`);
  } else {
    render($sessions, html`${state.sessions.map((s) => html`
      <button type="button" class="sess" role="listitem" data-id="${s.id}" aria-current="${s.id === state.cur ? 'page' : 'false'}">
        <span class="sess-top"><strong class="sess-title">${s.title || 'Untitled'}</strong><small class="sess-time">${listTime(s.updated)}</small></span>
        <span class="sess-sub">
          <span class="badge ${stateClass(s.state)}">${stateLabel(s.state)}</span>
          ${s.tainted ? html`<span class="badge warn" title="This session read untrusted content">Tainted</span>` : ''}
          <small class="muted">${s.owner}</small>
        </span>
      </button>`)}`);
  }
  const waiting = state.sessions.filter((s) => s.state === 'confirming').length;
  document.title = waiting ? `(${waiting}) Raygent` : 'Raygent';
}

$sessions.addEventListener('click', (e) => {
  const b = e.target.closest('[data-id]');
  if (b) open(b.dataset.id);
});

function listStream() {
  const es = new EventSource('/api/sessions/stream');
  es.addEventListener('sessions', (m) => {
    try { state.sessions = JSON.parse(m.data); } catch { return; }
    renderSessions();
    renderHead();
  });
  // EventSource reconnects by itself, and the app sends the whole list again on connect.
}

// ---------- one session ----------

function open(id) {
  state.cur = id;
  history.replaceState(null, '', id ? '#' + enc(id) : location.pathname);
  $app.dataset.view = 'chat';
  renderSessions();
  follow(id);
  $text.focus({ preventScroll: true });
}

$('new').addEventListener('click', () => { open(null); $text.focus(); });
$('back').addEventListener('click', () => { $app.dataset.view = 'list'; });
// Android's Back button asks the page first (the APK calls this): leave a session for the
// list on a phone, else let Android close the app.
globalThis.raygentBack = () => {
  if ($app.dataset.view === 'chat' && getComputedStyle($('back')).display !== 'none') { $app.dataset.view = 'list'; return true; }
  return false;
};

function stopFollow() {
  state.gen++;
  clearTimeout(state.retry);
  if (state.es) state.es.close();
  state.es = null;
}

// follow shows a session: replays its events from the start, then follows. When the connection
// drops it reconnects from the last Seq it applied, so nothing is shown twice or missed.
function follow(id) {
  stopFollow();
  state.tl = new Timeline();
  state.open = new Set();
  state.online = true;
  renderAll(true);
  if (!id) return;
  const gen = state.gen;
  let wait = 500;
  const connect = () => {
    if (gen !== state.gen) return;
    const es = new EventSource(`/api/sessions/${enc(id)}/events?after=${state.tl.lastSeq}`);
    state.es = es;
    es.onopen = () => { wait = 500; if (!state.online) { state.online = true; renderHead(); } };
    es.onmessage = (m) => {
      if (gen !== state.gen) return;
      let ev;
      try { ev = JSON.parse(m.data); } catch { return; }
      if (state.tl.apply(ev)) schedule();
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
    title: state.tl.title || i?.title || (state.cur ? 'Session' : 'New session'),
    state: live ? state.tl.state : (i?.state || 'idle'),
    owner: i?.owner || '',
    tainted: !!(i?.tainted || state.tl.tainted),
  };
}

function renderHead() {
  const c = current();
  const running = !!state.cur && (c.state === 'running' || c.state === 'confirming');
  $cancel.hidden = !running;
  render($who, html`<span class="who-main"><strong class="who-title">${c.title}</strong>
    <small class="who-sub">${state.cur ? html`<span class="badge ${stateClass(c.state)}">${stateLabel(c.state)}</span>` : ''}
    ${c.owner ? html`<span class="muted">${c.owner}</span>` : ''}
    ${c.tainted ? html`<span class="badge warn" title="This session read untrusted content">Tainted</span>` : ''}
    ${state.online ? '' : html`<span class="badge err">Reconnecting</span>`}</small></span>`);
  $text.placeholder = !state.cur ? 'Ask Raygent to do something' : running ? 'Add a follow-up (queued for the next step)' : 'Follow up';
}

// ---------- the timeline ----------

function renderTimeline(forceBottom) {
  const near = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 80;
  const tl = state.tl;
  const parts = tl.items.map(itemHTML);
  if (tl.usage) parts.push(html`<div class="usage live">${usageLine(tl.usage)} so far</div>`);
  if (!parts.length) {
    parts.push(state.cur
      ? html`<div class="empty small"><p>Nothing in this session yet.</p></div>`
      : html`<div class="empty"><sol-icon name="agent"></sol-icon><h3>New session</h3><p>Describe a task. Raygent works in a sandbox and asks you before anything risky.</p></div>`);
  }
  render($timeline, html`${parts}`);
  if (forceBottom || near) $scroll.scrollTop = $scroll.scrollHeight;
}

function itemHTML(it) {
  switch (it.kind) {
    case 'user': return html`<div class="msg user"><div class="bubble"><span class="text">${it.text}</span><small class="meta">${clock(it.time)}</small></div></div>`;
    case 'assistant': return html`<div class="msg assistant"><div class="md">${raw(markdown(it.text))}</div></div>`;
    case 'reasoning': return html`<details class="reasoning" data-key="${it.key}" ${state.open.has(it.key) ? raw('open') : ''}><summary>Thinking</summary><div class="md">${raw(markdown(it.text))}</div></details>`;
    case 'tool': return toolHTML(it);
    case 'confirm': return confirmHTML(it);
    case 'notice': return html`<div class="notice ${it.tone}">${it.text}</div>`;
    case 'usage': return html`<div class="usage">${usageLine(it)}</div>`;
    default: return html``;
  }
}

const decisionLabel = { allow: 'Allowed', confirm: 'Confirmed', deny: 'Denied' };
const decisionClass = { allow: 'ok', confirm: 'warn', deny: 'err' };

function rulesHTML(d) {
  if (!d) return html``;
  return html`<div class="rules"><span class="muted">Rules</span>
    ${(d.rules || []).length ? d.rules.map((r) => html`<code class="rule">${r}</code>`) : html`<span class="muted">none matched</span>`}
    ${d.reason ? html`<div class="reason">${d.reason}</div>` : ''}</div>`;
}

function toolHTML(it) {
  const d = it.decision, r = it.result;
  const dl = d ? decisionLabel[d.action] || d.action : '';
  const denied = it.status === 'denied';
  return html`<details class="tool ${it.status}" data-key="${it.key}" ${state.open.has(it.key) ? raw('open') : ''}>
    <summary>
      <span class="dot" aria-hidden="true"></span>
      <strong class="tool-name">${it.call.tool}</strong>
      <span class="tool-sum">${callSummary(it.call)}</span>
      ${d ? html`<span class="badge ${decisionClass[d.action] || ''}">${denied ? 'Denied' : dl}</span>` : ''}
      ${r ? html`<small class="muted">${fmtMillis(r.millis)}</small>` : it.status === 'running' ? html`<small class="muted">running</small>` : ''}
      ${denied && d?.reason ? html`<span class="reason denied-reason">${d.reason}</span>` : ''}
    </summary>
    <div class="tool-body">
      <h4>Arguments</h4>
      <pre class="args">${prettyArgs(it.call.arguments)}</pre>
      ${rulesHTML(d)}
      ${r ? html`<h4>${r.is_error ? 'Error' : 'Result'}</h4>
        <pre class="out ${r.is_error ? 'err' : ''}">${r.output}</pre>
        ${r.truncated ? html`<div class="truncated">Output truncated${r.saved_at ? html`. Full output saved at <code>${r.saved_at}</code>` : ''}.</div>` : ''}` : ''}
    </div></details>`;
}

function confirmHTML(it) {
  const c = it.confirm;
  if (it.status === 'answered') {
    return html`<div class="notice ${it.answer === 'deny' ? 'err' : 'ok'}">${answerLabel(it.answer)}: <strong>${c.call.tool}</strong> ${callSummary(c.call)}</div>`;
  }
  const busy = state.busy.has(c.id);
  return html`<section class="confirm" aria-label="Confirmation needed">
    <h3><sol-icon name="alert"></sol-icon> Confirmation needed${c.node ? html`<small class="muted"> on ${c.node}</small>` : ''}</h3>
    <div class="confirm-call"><strong>${c.call.tool}</strong> <span>${callSummary(c.call, 160)}</span></div>
    <pre class="args">${prettyArgs(c.call.arguments)}</pre>
    ${rulesHTML({ rules: c.rules, reason: c.reason })}
    <div class="answers">${ANSWERS.map((a) => html`
      <button type="button" class="${a.answer === 'deny' ? 'danger' : a.answer === 'once' ? 'primary' : ''}" data-confirm="${c.id}" data-answer="${a.answer}" ${busy ? raw('disabled') : ''}>${a.label}</button>`)}</div>
    <p class="always-note">Always saves a rule for <code>${c.match}</code></p>
  </section>`;
}

$timeline.addEventListener('toggle', (e) => {
  const d = e.target;
  if (!(d instanceof HTMLDetailsElement) || !d.dataset.key) return;
  if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key);
}, true);

$timeline.addEventListener('click', async (e) => {
  const b = e.target.closest('[data-confirm]');
  if (!b || !state.cur) return;
  const id = b.dataset.confirm;
  state.busy.add(id);
  renderTimeline(false);
  try { await call('raygent.confirm', { session: state.cur, id, answer: b.dataset.answer }); } catch (err) { fail(err); } finally { state.busy.delete(id); renderTimeline(false); }
});

$cancel.addEventListener('click', async () => {
  if (!state.cur) return;
  try { await call('raygent.cancel', { session: state.cur }); } catch (e) { fail(e); }
});

// ---------- composer ----------

function autosize() {
  $text.style.height = 'auto';
  $text.style.height = Math.min($text.scrollHeight, 160) + 'px';
}
$text.addEventListener('input', autosize);
$text.addEventListener('keydown', (e) => { if (sendsOnKey(e)) { e.preventDefault(); $('compose').requestSubmit(); } });

$('compose').addEventListener('submit', async (e) => {
  e.preventDefault();
  const text = $text.value;
  if (!text.trim() || state.sending) return;
  state.sending = true;
  try {
    if (!state.cur) {
      const out = await call('raygent.start', { prompt: text });
      $text.value = '';
      open(out.session);
    } else {
      await call('raygent.prompt', { session: state.cur, text });
      $text.value = '';
    }
    autosize();
  } catch (err) { fail(err); } finally { state.sending = false; }
});

// ---------- status ----------

async function loadStatus() {
  try { state.status = await call('raygent.status', {}); } catch (e) { fail(e); return null; }
  const s = state.status;
  const notes = [];
  if (s.note) notes.push(html`<div class="banner">${s.note}</div>`);
  if (!s.model_configured && !s.note) notes.push(html`<div class="banner">No model is configured, so tasks cannot run. Run <code>raygent init</code> and fill in the endpoint and key.</div>`);
  render($notes, html`${notes}`);
  return s;
}

$('status-btn').addEventListener('click', async () => {
  const s = (await loadStatus()) || state.status;
  if (!s) return;
  const sb = s.sandbox || {};
  render($('status-body'), html`<div class="list">
    <div class="srow" data-item><span class="grow">Node</span><strong>${s.node}</strong></div>
    <div class="srow" data-item><span class="grow">Version</span><span>${s.version}</span></div>
    <div class="srow" data-item><span class="grow">Model</span>${s.model_configured ? html`<span class="badge ok">${s.model || 'configured'}</span>` : html`<span class="badge err">Not configured</span>`}</div>
    <div class="srow" data-item><span class="grow">Sandbox</span>${sb.available ? html`<span class="badge ok">Available</span>` : html`<span class="badge err">Unavailable</span>`}</div>
  </div>
  ${sb.available
    ? html`<p class="muted status-note">Landlock ABI ${sb.landlock}${sb.netns ? ', own network namespace' : ''}${sb.rootfs ? html`, root filesystem <code>${sb.rootfs}</code>` : ''}.</p>`
    : html`<p class="muted status-note">${sb.reason || 'The sandbox is not set up. Without it the shell tool is off.'}</p>`}
  ${s.note ? html`<p class="status-note">${s.note}</p>` : ''}`);
  $('status').show();
});

// ---------- start ----------

listStream();
loadStatus();
if (state.cur) open(state.cur); else { renderAll(true); renderSessions(); }
