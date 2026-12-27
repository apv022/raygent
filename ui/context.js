// The context bar: where this chat runs, on what project, what it may do, which model answers and
// what is running. Each part opens a small panel that changes it in place. (The access panel is
// access.js, the model list models.js.)
import { open } from '/chat.js';
import { openCoderDialog, useProject } from '/coder.js';
import { fmtClock, modeOf, needsYou, runnerLabel, taskChangeCount, turnModel } from '/lib.js';
import { closePop, openPop, popAnchor, popOpen, setPop } from '/pop.js';
import { allProcs, loadProcs, openProcess } from '/processes.js';
import { chooseRunner, loadSettings, openSettings } from '/settings.js';
import { startNew } from '/sidebar.js';
import { html, render } from '/sol.js';
import { $, $text, info, state } from '/state.js';
import { loadWorkspace, openChanges } from '/workspace.js';

const base = (p) => String(p || '').replace(/\/+$/, '').split('/').pop() || p || '';

// put draws a chip only when it changed, so nothing watching or focused in the bar is disturbed.
function put(el, body, title, hidden = false) {
  el.hidden = hidden;
  if (hidden) return;
  if (el._was !== body.value) { el._was = body.value; render(el, body); }
  if (el.title !== title) { el.title = title; el.setAttribute('aria-label', title); }
}

/** runnerFacts names the runner of this chat and says whether it can work now. */
export function runnerFacts() {
  const st = state.settings, s = state.status;
  let name = st?.host_name || (s?.remote && s.node !== 'none' ? s.node : '') || (st?.client_only || s?.remote ? 'Select runner' : s?.node || 'This device');
  const picked = st?.devices?.find((d) => d.id === st?.host);
  const ready = st?.host ? picked?.state === 'ready' || (picked && picked.state === undefined && picked.online) : !st?.client_only;
  const words = st?.host ? (ready ? 'Ready' : picked ? runnerLabel(picked) : 'Unavailable') : st?.client_only ? 'Choose a paired runner' : 'This device';
  return { name, ready: ready && !state.sessionsErr && state.online, words, auto: !!st?.host_auto, known: !!(st || s), bad: !!st?.host && !ready };
}

/** projectOf is the folder of the open Coder task, or the one a new task will use. */
export const projectOf = () => (state.cur ? info()?.project : state.coderProject?.path) || '';

export function renderContext(c, mode) {
  const i = info(), r = runnerFacts();
  for (const id of ['project-chip', 'model-chip']) $(id).classList.toggle('ctx-lib', !!state.libChat); // a library chat has neither
  put($('runner-chip'), html`<span class="dot ${r.ready ? 'dot-ok' : r.bad || state.sessionsErr ? 'dot-bad' : ''}" aria-hidden="true"></span><span class="ctx-t">${r.name}${r.bad ? ' · Not ready' : ''}</span>`,
    'Run tasks on ' + r.name + (r.bad ? ' · Not ready' : '') + (r.auto ? ' (automatic)' : '') + '. ' + r.words, !r.known);

  const folder = projectOf(), ws = state.ws, n = ws && !ws.error ? taskChangeCount(ws) : 0;
  put($('project-chip'), folder
    ? html`<sol-icon name="folder"></sol-icon><span class="ctx-t">${base(folder)}</span>${ws?.branch ? html`<span class="ctx-sub">${ws.branch}</span>` : ''}${n ? html`<span class="ctx-n">+${n}</span>` : ''}`
    : html`<sol-icon name="folder"></sol-icon><span class="ctx-t">${mode === 'coder' ? 'Choose a project' : 'No project'}</span>`,
  folder ? `Project ${folder}${ws?.branch ? ' on ' + ws.branch : ''}${n ? `, ${n} changed` : ''}${state.cur ? '' : '. Nothing runs until you send'}` : 'Choose a project to work on code', !(folder || !state.cur || mode === 'coder'));

  $('project-chip').classList.toggle('ctx-none', !folder && mode !== 'coder');

  const running = !!state.cur && (c.state === 'running' || c.state === 'confirming');
  const next = state.online && !running && (i?.model_override || (!state.cur && state.draftModel));
  const used = state.cur ? turnModel(state.tl.items) : null;
  const label = next || used?.model || (state.status?.remote || state.status?.model_configured ? state.status.model : '') || (state.cur ? 'Model' : 'Set up a model');
  const effort = i?.reasoning_effort || (!state.cur && state.draftEffort) || '';
  put($('model-chip'), html`<sol-icon name="bolt"></sol-icon><span class="ctx-t">${label}</span>${effort ? html`<span class="ctx-sub">${effort}</span>` : ''}`,
    (next ? 'Next model: ' : used?.previous ? 'Last known model: ' : used?.requested ? 'Requested model: ' : 'Model: ') + label + (effort ? `, ${effort} effort` : ''));

  const w = work();
  const busy = w.running.length + w.procs.length;
  put($('work-chip'), html`${w.waiting.length ? html`<span class="dot dot-wait" aria-hidden="true"></span><span class="ctx-t">${w.waiting.length}<span class="wide"> ${w.waiting.length === 1 ? 'needs' : 'need'} you</span></span>` : ''}
    ${busy ? html`<span class="spin" aria-hidden="true"></span><span class="ctx-t">${busy}<span class="wide"> running</span></span>` : ''}`,
  [w.waiting.length && `${w.waiting.length} waiting for you`, busy && `${busy} running`].filter(Boolean).join(', ') || 'Nothing is running', !busy && !w.waiting.length);
  if (popOpen() && popAnchor() === $('work-chip')) setPop($('work-chip'), workBody());
}

/** work is everything going on now, in every chat of this runner. */
export function work() {
  const live = state.sessions.filter((s) => !s.archived);
  return { waiting: live.filter(needsYou), running: live.filter((s) => s.state === 'running'), paused: live.filter((s) => s.state === 'paused'), procs: allProcs().filter((p) => p.state === 'running') };
}

const row = (o) => html`<button type="button" class="pop-row" data-pop="${o.id}" ${o.current !== undefined ? html`aria-current="${String(!!o.current)}"` : ''} ${o.disabled ? html`disabled` : ''}>
  ${o.lead || ''}<span class="pop-text"><span class="pop-t">${o.title}</span>${o.sub ? html`<span class="pop-sub">${o.sub}</span>` : ''}</span>${o.end || (o.current ? html`<sol-icon name="check"></sol-icon>` : '')}</button>`;

// ---------- runner ----------

function runnerBody() {
  const st = state.settings;
  if (!st) return html`<p class="why">Checking the runners…</p>`;
  const dot = (d) => html`<span class="dot ${d.state === 'ready' || (d.state === undefined && d.online) ? 'dot-ok' : ''}" aria-hidden="true"></span>`;
  const devices = st.devices || [];
  const here = !st.host && !st.client_only;
  return html`<div class="pop-list">
    ${!st.client_only ? row({ id: 'r:local', current: here, title: state.status?.node && here ? state.status.node : 'This device', sub: here ? 'This device' : 'Run tasks here', lead: html`<span class="dot dot-ok" aria-hidden="true"></span>` }) : ''}
    ${devices.map((d) => row({ id: 'r:' + d.id, current: st.host === d.id && !st.host_auto, title: d.name || d.id, sub: runnerLabel(d).slice((d.name || '').length).replace(/^ \(|\)$/g, '') || (d.online ? 'Online' : 'Offline'), lead: dot(d) }))}
    ${devices.length > 1 || st.client_only ? row({ id: 'r:', current: st.host_auto, title: 'Choose automatically', sub: 'The Anchor first, then whatever is ready', lead: html`<sol-icon name="refresh"></sol-icon>` }) : ''}
    ${!devices.length && !st.client_only ? html`<p class="why">Pair another computer in Sol to run tasks there.</p>` : ''}</div>
    <div class="pop-foot"><button type="button" class="linkish" data-pop="settings">Runner settings</button></div>`;
}

$('runner-chip').addEventListener('click', () => {
  const chip = $('runner-chip');
  const el = openPop(chip, { title: 'Run tasks on', body: runnerBody() });
  loadSettings(false).then(() => setPop(chip, runnerBody()));
  el.addEventListener('click', async (e) => {
    const b = e.target.closest('[data-pop]');
    if (!b) return;
    closePop();
    if (b.dataset.pop === 'settings') { openSettings('runner'); return; }
    const id = b.dataset.pop.slice(2), d = state.settings?.devices?.find((x) => x.id === id);
    if (b.getAttribute('aria-current') !== 'true') await chooseRunner(id, d?.name || '');
  });
});

// ---------- project ----------

/** recentProjects are the folders Coder tasks used on this runner, newest first. */
export function recentProjects() {
  const seen = new Map();
  for (const s of state.sessions) if (modeOf(s) === 'coder' && s.project && !seen.has(s.project)) seen.set(s.project, s);
  return [...seen.values()].slice(0, 8);
}

function projectBody() {
  const folder = projectOf(), ws = state.ws, i = info();
  const n = ws && !ws.error ? taskChangeCount(ws) : 0;
  if (state.cur) {
    return html`<dl class="pop-facts"><dt>Folder</dt><dd><code>${folder || 'not recorded'}</code></dd>
      ${ws?.branch || ws?.head ? html`<dt>Branch</dt><dd><code>${ws.branch || 'detached ' + ws.head.slice(0, 7)}</code></dd>` : ''}
      <dt>Changes</dt><dd>${!ws ? 'Checking…' : ws.error ? ws.error : !ws.repo ? 'Not a git repository' : n ? `${n} ${n === 1 ? 'file' : 'files'}${ws.since && !ws.since.unreadable ? ' in this task' : ''}` : 'None'}</dd>
      <dt>Works in</dt><dd>${i?.location === 'host' ? 'Host, this device itself' : html`Podman, its own container, with the folder at <code>/work</code>`}</dd>
      <dt>Network</dt><dd>${i?.location === 'host' || i?.project_network === 'pasta' ? 'Internet on' : i?.project_network === 'none' ? 'Offline' : 'Not reported'}</dd></dl>
      <div class="pop-foot">${ws?.repo ? html`<button type="button" class="mini mini-go" data-pop="changes">Review changes</button>` : ''}
        ${folder ? html`<button type="button" class="mini" data-pop="again">New task here</button>` : html`<button type="button" class="mini" data-pop="browse">New coding task</button>`}</div>`;
  }
  const list = recentProjects();
  return html`<div class="pop-list">
    ${row({ id: 'none', current: state.mode !== 'coder', title: 'No project', sub: 'A plain chat', lead: html`<sol-icon name="edit"></sol-icon>` })}
    ${list.map((s) => row({ id: 'p:' + s.project, current: folder === s.project, title: base(s.project), sub: s.project, lead: html`<sol-icon name="folder"></sol-icon>` }))}
    ${folder && !list.some((s) => s.project === folder) ? row({ id: 'p:' + folder, current: true, title: base(folder), sub: folder, lead: html`<sol-icon name="folder"></sol-icon>` }) : ''}</div>
    <div class="pop-foot"><button type="button" class="linkish" data-pop="browse">Another folder…</button></div>`;
}

$('project-chip').addEventListener('click', () => {
  const chip = $('project-chip');
  const el = openPop(chip, { title: 'Project', body: projectBody() });
  if (state.cur && !state.ws) loadWorkspace(state.cur).then(() => setPop(chip, projectBody()));
  el.addEventListener('click', (e) => {
    const b = e.target.closest('[data-pop]');
    if (!b) return;
    const act = b.dataset.pop, folder = projectOf();
    closePop();
    if (act === 'changes') openChanges();
    else if (act === 'browse') openCoderDialog({});
    else if (act === 'again') useProject(folder);
    else if (act === 'none') { if (state.mode === 'coder') { const t = $text.value; startNew('chat'); if (t && !$text.value) $text.value = t; $text.focus(); } }
    else if (act.startsWith('p:') && act.slice(2) !== folder) useProject(act.slice(2), $text.value);
  });
});

// ---------- running work ----------

function workBody() {
  const w = work();
  const chat = (s, sub, cls) => row({ id: 's:' + s.id, title: s.title || 'Untitled', sub, lead: cls === 'spin' ? html`<span class="spin" aria-hidden="true"></span>` : html`<span class="dot ${cls}" aria-hidden="true"></span>`, end: html`<sol-icon name="chevron"></sol-icon>` });
  const progress = (s) => { const b = s.plan?.batch; const it = s.plan?.items?.find((x) => x.status === 'active'); return b ? `${b.done} of ${b.total}` + (it ? ` · ${it.text}` : '') : it?.text || 'Working'; };
  const title = (id) => state.sessions.find((s) => s.id === id)?.title || '';
  return html`<div class="pop-list">
    ${w.waiting.map((s) => chat(s, 'Waiting for your answer', 'dot-wait'))}
    ${w.running.map((s) => chat(s, progress(s), 'spin'))}
    ${w.paused.map((s) => chat(s, 'Paused' + (s.plan?.blocker ? ' · ' + s.plan.blocker : ''), 'dot-pause'))}
    ${w.procs.length ? html`<p class="pop-label">Background</p>` : ''}
    ${w.procs.map((p) => row({ id: `x:${p.session}:${p.id}`, title: html`<code>${p.command}</code>`, sub: [fmtClock(Date.now() - Date.parse(p.started)), title(p.session)].filter(Boolean).join(' · '), lead: html`<sol-icon name="${p.pty ? 'edit' : 'device'}"></sol-icon>`, end: html`<sol-icon name="chevron"></sol-icon>` }))}
    ${!w.waiting.length && !w.running.length && !w.paused.length && !w.procs.length ? html`<p class="why">Nothing is running.</p>` : ''}</div>`;
}

$('work-chip').addEventListener('click', () => {
  const chip = $('work-chip');
  const el = openPop(chip, { title: 'Running now', body: workBody(), className: 'pop-wide' });
  loadProcs().then(() => setPop(chip, workBody()));
  el.addEventListener('click', (e) => {
    const b = e.target.closest('[data-pop]');
    if (!b) return;
    const [kind, session, id] = [b.dataset.pop[0], ...b.dataset.pop.slice(2).split(':')];
    closePop();
    if (kind === 's') open(session);
    else openProcess(session, id);
  });
});
