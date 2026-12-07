// Raygent UI. Everything it does is an action (sol.call) or a read-only event stream the app
// serves for the UI (/api/sessions/...). Every value that came from data reaches the DOM through
// html`` (escaped); model text goes through markdown(), which escapes before it formats.
import { call, html, raw, render } from '/sol.js';
import { toast } from '/kit/kit.js';
import {
  Timeline, markdown, listTime, clock, fmtMillis, usageLine, prettyArgs, callSummary,
  stateLabel, answerLabel, sendsOnKey,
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
  learned: null,
  settings: null,
  ruleSel: '',
  explainCall: '',
  explainOut: '',
  sending: false,
};

const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
const enc = encodeURIComponent;
const info = () => state.sessions.find((s) => s.id === state.cur) || null;

// ---------- session list ----------

// Each session shows a short beam whose colour is its state: the same language as the timeline.
function renderSessions() {
  if (!state.sessions.length) {
    render($sessions, html`<p class="side-empty">Tasks you start show up here.</p>`);
  } else {
    render($sessions, html`${state.sessions.map((s) => html`
      <button type="button" class="sess st-${s.state} ${s.tainted ? 'is-tainted' : ''}" role="listitem" data-id="${s.id}" aria-current="${s.id === state.cur ? 'page' : 'false'}">
        <span class="sess-beam" aria-hidden="true"></span>
        <span class="sess-title">${s.title || 'Untitled'}</span>
        <span class="sess-meta">${stateWord(s)}<span class="sess-time">${listTime(s.updated)}</span></span>
      </button>`)}`);
  }
  const waiting = state.sessions.filter((s) => s.state === 'confirming').length;
  document.title = waiting ? `(${waiting}) Raygent` : 'Raygent';
}

function stateWord(s) {
  const w = { running: 'Working', confirming: 'Waiting for you', failed: 'Failed', idle: 'Done' }[s.state] || stateLabel(s.state);
  return html`<span class="sess-state">${w}${s.tainted ? ', read untrusted content' : ''}</span>${s.owner ? html`<span class="sess-node">${s.owner}</span>` : ''}`;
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
  if (!$('settings').hidden) { $('settings').hidden = true; $('chat').hidden = false; }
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
  $('draft').hidden = !state.cur || running || state.tl.lastSeq === 0;
  $app.dataset.state = state.cur ? c.state : 'new';
  render($who, state.cur ? html`<span class="who-title">${c.title}</span>
    <span class="who-sub">${stateWord({ state: c.state, tainted: c.tainted, owner: c.owner })}
    ${state.online ? '' : html`<span class="offline">Reconnecting</span>`}</span>` : html`<span class="who-title">New task</span>`);
  $text.placeholder = !state.cur ? 'What should Raygent do?' : running ? 'Add to the task; it reads this at its next step' : 'Follow up on this task';
}

// ---------- the timeline ----------

const EXAMPLES = [
  'Run the tests and fix whatever fails',
  'Find every TODO in this repo and list them by file',
  'Update the README to match the current CLI flags',
];

function renderTimeline(forceBottom) {
  const near = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 80;
  const tl = state.tl;
  if (!tl.items.length) {
    render($timeline, state.cur
      ? html`<p class="quiet-line">Loading this session…</p>`
      : html`<div class="hello">
          <h2>Hand off a task.</h2>
          <p>Raygent works through it step by step. Each step is checked against your rules; anything they mark for review waits here for you.</p>
          <div class="examples">${EXAMPLES.map((x) => html`<button type="button" class="example" data-example="${x}">${x}</button>`)}</div>
        </div>`);
    return;
  }
  // Group into runs: a prompt and the steps that answer it. Taint is sticky, so every step
  // after the first taint notice is drawn on a hatched beam.
  const runs = [];
  let run = null, tainted = false;
  for (const it of tl.items) {
    if (it.kind === 'user' || !run) { run = { head: it.kind === 'user' ? it : null, steps: [] }; runs.push(run); if (it.kind === 'user') continue; }
    if (it.kind === 'notice' && it.tone === 'warn' && /^Tainted/.test(it.text)) tainted = true;
    run.steps.push({ it, tainted });
  }
  const live = tl.state === 'running' || tl.state === 'confirming';
  render($timeline, html`${runs.map((r, i) => html`
    <section class="run ${live && i === runs.length - 1 ? 'live' : ''}">
      ${r.head ? html`<header class="task"><h2>${r.head.text}</h2><time>${clock(r.head.time)}</time></header>` : ''}
      <ol class="beam">${r.steps.map(({ it, tainted }) => html`<li class="step k-${it.kind} ${it.status ? 's-' + it.status : ''} ${it.tone ? 't-' + it.tone : ''} ${tainted ? 'tainted' : ''}">${itemHTML(it)}</li>`)}
        ${live && i === runs.length - 1 ? html`<li class="step k-head" aria-label="Working"><span class="head-dot"></span></li>` : ''}
      </ol>
    </section>`)}
    ${tl.usage ? html`<p class="usage">${usageLine(tl.usage)} so far</p>` : ''}`);
  if (forceBottom || near) $scroll.scrollTop = $scroll.scrollHeight;
}

function itemHTML(it) {
  switch (it.kind) {
    case 'assistant': return html`<div class="md">${raw(markdown(it.text))}</div>`;
    case 'reasoning': return html`<details class="thinking" data-key="${it.key}" ${state.open.has(it.key) ? raw('open') : ''}><summary>Thinking</summary><div class="md">${raw(markdown(it.text))}</div></details>`;
    case 'tool': return toolHTML(it);
    case 'confirm': return confirmHTML(it);
    case 'notice': return html`<p class="notice">${it.text}</p>`;
    case 'usage': return html`<p class="usage">${usageLine(it)}</p>`;
    case 'call': return callHTML(it);
    default: return html``;
  }
}

const num = (n) => (n || 0).toLocaleString();

// One model call: a quiet line that opens to what it cost and how fast it was.
function callHTML(it) {
  const u = it.usage;
  const secs = u.millis ? (u.millis / 1000).toFixed(u.millis < 10000 ? 1 : 0) + ' s' : '';
  const rate = u.millis && u.output ? Math.round(u.output / (u.millis / 1000)) : 0;
  return html`<details class="call" data-key="${it.key}" ${state.open.has(it.key) ? raw('open') : ''}>
    <summary>${u.role === 'compaction' ? 'Summarised with' : 'Thought with'} <span class="call-model">${u.model}</span>${secs ? html` for ${secs}` : ''}</summary>
    <dl class="call-facts">
      <dt>Prompt</dt><dd>${num(u.input)} tokens${u.cached != null ? html`, ${num(u.cached)} from cache` : ''}</dd>
      <dt>Reply</dt><dd>${num(u.output)} tokens${rate ? html`, ${num(rate)} per second` : ''}</dd>
      ${u.first_millis ? html`<dt>First token</dt><dd>${(u.first_millis / 1000).toFixed(1)} s</dd>` : ''}
      <dt>Cost</dt><dd>${u.cost_usd != null ? '$' + u.cost_usd.toFixed(5) : 'unknown (no price set for this model)'}</dd>
    </dl>
  </details>`;
}

function rulesHTML(d) {
  if (!d) return html``;
  const names = d.rules || [];
  return html`<p class="why">${names.length ? html`Rule ${names.map((r, i) => html`${i ? ', ' : ''}<code>${r}</code>`)}` : 'No rule matched'}${d.reason ? html`: ${d.reason}` : ''}</p>`;
}

function toolHTML(it) {
  const d = it.decision, r = it.result;
  const denied = it.status === 'denied';
  const extra = d && d.action === 'confirm' ? 'you approved' : '';
  return html`<details class="tool" data-key="${it.key}" ${state.open.has(it.key) ? raw('open') : ''}>
    <summary>
      <span class="tool-name">${it.call.tool}</span>
      <span class="tool-sum">${callSummary(it.call)}</span>
      <span class="tool-end">${denied ? 'refused' : r ? fmtMillis(r.millis) : it.status === 'running' ? 'running' : ''}${extra ? html` <em>${extra}</em>` : ''}</span>
    </summary>
    ${denied && d?.reason ? html`<p class="refusal">${d.reason}</p>` : ''}
    <div class="tool-body">
      <pre class="args">${prettyArgs(it.call.arguments)}</pre>
      ${rulesHTML(d)}
      ${r ? html`<pre class="out ${r.is_error ? 'err' : ''}">${r.output || '(no output)'}</pre>
        ${r.truncated ? html`<p class="why">Cut short for the model${r.saved_at ? html`; the full output is in <code>${r.saved_at}</code>` : ''}.</p>` : ''}` : ''}
    </div></details>`;
}

const ANSWER_COPY = { once: 'Allow once', task: 'Allow for this task', always: 'Always allow', deny: 'Refuse' };

function confirmHTML(it) {
  const c = it.confirm;
  if (it.status === 'answered') {
    return html`<p class="answered ${it.answer === 'deny' ? 'no' : 'yes'}"><span class="tool-name">${c.call.tool}</span> ${answerLabel(it.answer)}</p>`;
  }
  const busy = state.busy.has(c.id);
  return html`<section class="gate" aria-label="Raygent is waiting for you">
    <p class="gate-q">Allow this?${c.node ? html` <span class="gate-node">on ${c.node}</span>` : ''}</p>
    <pre class="gate-call"><span class="tool-name">${c.call.tool}</span> ${callSummary(c.call, 400)}</pre>
    ${rulesHTML({ rules: c.rules, reason: c.reason })}
    <div class="answers">${['once', 'task', 'always', 'deny'].map((a) => html`
      <button type="button" class="ans ans-${a}" data-confirm="${c.id}" data-answer="${a}" ${busy ? raw('disabled') : ''}>${ANSWER_COPY[a]}</button>`)}</div>
    ${c.match ? html`<p class="why">Always allow saves a rule for <code>${c.match}</code></p>` : ''}
  </section>`;
}

$timeline.addEventListener('click', (e) => {
  const x = e.target.closest('[data-example]');
  if (!x) return;
  $text.value = x.dataset.example;
  autosize();
  $text.focus();
});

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
  if (s.note) notes.push(html`<p class="note">${s.note}${s.model_configured ? '' : html` <button type="button" class="linkish" data-open-setup>Set up a model</button>`}</p>`);
  if (!s.model_configured && !s.note) notes.push(html`<p class="note">No model is set up, so tasks can't run. Add <code>[models.main]</code> to the agent's config.toml and its key to secrets.toml.</p>`);
  render($notes, html`${notes}`);
  return s;
}

// ---------- settings ----------

function showStatus() { openSettings(); }

async function openSettings() {
  $('chat').hidden = true;
  $('settings').hidden = false;
  $app.dataset.view = 'chat';
  await Promise.all([loadStatus(), loadSettings()]);
}

function closeSettings() {
  $('settings').hidden = true;
  $('chat').hidden = false;
  if (getComputedStyle($('back')).display !== 'none') $app.dataset.view = 'list';
}

async function loadSettings() {
  try { state.settings = await call('raygent.settings', {}); } catch (e) { state.settings = null; }
  renderSettings();
}

function modelForm(role, m, s) {
  const main = role === 'main';
  return html`<form class="setup" data-role="${role}" autocomplete="off">
    <label>Endpoint<input name="base_url" type="url" ${main ? raw('required') : ''} value="${m?.base_url || 'https://openrouter.ai/api/v1'}"></label>
    <label>Model<input name="model" ${main ? raw('required') : ''} placeholder="${main ? 'e.g. gpt-4.1-mini or qwen/qwen3-coder' : 'Empty: use the main model'}" value="${m?.model || ''}"></label>
    <label>API key<input name="key" type="password" placeholder="${m ? 'Leave empty to keep the current key' : main ? 'sk-…' : 'Empty: use the main key'}"></label>
    <div class="row-actions"><button type="submit" class="save">Save${main ? ' and restart the agent' : ''}</button>
    ${!main && m ? html`<button type="button" class="mini" data-drop-cheap>Use the main model</button>` : ''}</div>
  </form>`;
}

function renderSettings() {
  const s = state.status || {}, st = state.settings;
  const sb = s.sandbox || {};
  if (!st) {
    render($('settings-body'), html`<h2>Model</h2>${modelForm('main', null, s)}`);
    return;
  }
  const sel = state.ruleSel && st.rules.find((r) => r.name === state.ruleSel) ? state.ruleSel : (st.rules[0]?.name || '');
  const rf = st.rules.find((r) => r.name === sel);
  render($('settings-body'), html`
    <section class="sec"><h2>Model</h2>
      <p class="why">Any OpenAI-compatible endpoint: OpenAI is <code>https://api.openai.com/v1</code>, OpenRouter <code>https://openrouter.ai/api/v1</code>. Keys stay on this device.</p>
      ${modelForm('main', st.main, s)}
      <h3>Cheap model</h3>
      <p class="why">Used for learning memory and skills and for summaries. Optional.</p>
      ${modelForm('cheap', st.cheap, s)}
    </section>

    <section class="sec"><h2>Shell and approvals</h2>
      <label class="switch"><input type="checkbox" data-setting="shell" ${st.shell ? raw('checked') : ''} ${st.shell_locked ? raw('disabled') : ''}>
        <span><strong>Shell</strong>
        <span class="why">${st.boxed
          ? 'On, inside the box: commands run as their own user and can change only your project, not your keys, rules or memory.'
          : st.shell_locked ? 'Turned on when Raygent was started.'
          : 'Lets the agent run commands. Here they run as you, with no sandbox. For real work, start Raygent with scripts/raygent-box.sh instead.'}</span></span></label>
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
    </section>

    <section class="sec"><h2>About</h2>
      <dl class="facts">
        <dt>Node</dt><dd>${s.node || ''}</dd>
        <dt>Version</dt><dd>${s.version || ''}</dd>
        <dt>Model</dt><dd>${s.model_configured ? (s.model || 'set up') : 'not set up'}</dd>
        <dt>Shell</dt><dd>${sb.available ? (sb.reason || 'on') : 'off'}</dd>
      </dl>
    </section>`);
}

$('status-btn').addEventListener('click', openSettings);
$('settings-back').addEventListener('click', closeSettings);

$('settings-body').addEventListener('change', async (e) => {
  const t = e.target;
  if (!t.dataset.setting) return;
  try {
    state.settings = await call('raygent.save_settings', { [t.dataset.setting]: t.checked });
    toast(t.checked ? `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} on. The agent restarted.` : `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} off. The agent restarted.`);
    await loadStatus();
    renderSettings();
  } catch (err) { fail(err); t.checked = !t.checked; }
});

$('settings-body').addEventListener('click', async (e) => {
  const tab = e.target.closest('[data-rulefile]');
  if (tab) { state.ruleSel = tab.dataset.rulefile; renderSettings(); return; }
  if (e.target.closest('[data-drop-cheap]')) {
    try { await call('raygent.setup', { role: 'cheap', base_url: '', model: '' }); toast('The cheap model now uses the main model.'); await loadSettings(); } catch (err) { fail(err); }
  }
});

$('settings-body').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = e.target, data = new FormData(f);
  const btn = f.querySelector('button[type=submit]');
  if (btn) btn.disabled = true;
  try {
    if (f.classList.contains('setup')) {
      await call('raygent.setup', { role: f.dataset.role, base_url: data.get('base_url'), model: data.get('model'), key: data.get('key') });
      toast('Model saved. The agent restarted.');
      await Promise.all([loadStatus(), loadSettings()]);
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
  try { state.learned = await call('raygent.learned', {}); } catch (e) { fail(e); return; }
  const pending = state.learned.skills.filter((s) => s.state === 'pending').length;
  render($('learned-count'), pending ? html`${pending}` : html``);
  renderLearned();
}

function renderLearned() {
  const L = state.learned;
  if (!L) return;
  const skill = (s) => html`<details class="item" data-key="sk-${s.name}" ${state.open.has('sk-' + s.name) ? raw('open') : ''}>
    <summary><span class="item-name">${s.name}</span><span class="item-desc">${s.description || ''}</span>
      <span class="item-meta">${s.pinned ? 'pinned' : ''}${s.uses ? html` ${s.uses} use${s.uses === 1 ? '' : 's'}` : ''}</span></summary>
    <pre class="item-body">${s.body}</pre>
    <div class="item-actions">${{
      pending: [['approve', 'Approve'], ['reject', 'Reject']],
      candidate: [['approve', 'Make it a skill'], ['reject', 'Dismiss']],
      active: [[s.pinned ? 'unpin' : 'pin', s.pinned ? 'Unpin' : 'Pin'], ['archive', 'Archive']],
      archived: [['restore', 'Restore']],
    }[s.state].map(([a, label]) => html`<button type="button" class="mini ${a === 'approve' ? 'mini-go' : ''}" data-skill="${s.name}" data-act="${a}">${label}</button>`)}</div>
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
        <pre class="item-body">${m.text}</pre>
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
      : await call('raygent.skill', { name: b.dataset.skill, action: b.dataset.act });
    renderLearned();
    loadLearned();
  } catch (err) { fail(err); }
});
$('draft').addEventListener('click', async () => {
  if (!state.cur) return;
  const b = $('draft');
  b.disabled = true;
  b.textContent = 'Drafting…';
  try {
    const out = await call('raygent.draft_skill', { session: state.cur });
    toast(`Drafted the skill “${out.skill}”. Review it in Memory & skills.`);
    loadLearned();
  } catch (err) { fail(err); } finally { b.disabled = false; b.textContent = 'Make a skill'; }
});

// ---------- start ----------

listStream();
loadLearned();
loadStatus().then((s) => { if (s && !s.model_configured) showStatus(); });
if (state.cur) open(state.cur); else { renderAll(true); renderSessions(); }
