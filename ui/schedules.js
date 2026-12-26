// Schedules of the selected runner, across its chats: what runs when, how the last run went, and
// a small form to make one. The runner keeps them and runs them; this page only asks
// (api-schedules.js).
import { scheduleClient } from '/api-schedules.js';
import { open } from '/chat.js';
import { patch } from '/dom.js';
import { toast } from '/kit/kit.js';
import { modeOf } from '/lib.js';
import { page, showPage } from '/pages.js';
import { planningPanel } from '/planning.js';
import { loadSettings } from '/settings.js';
import { html, raw } from '/sol.js';
import { $, state } from '/state.js';
import { fromWhen, relative, toWhen, words } from '/when.js';

const s = { items: null, error: '', busy: '', edit: null, openId: '', notice: '' };
const zoneHere = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
const client = () => scheduleClient(state.settings?.host || '');

/** nextSchedule is the one that runs next, for the start page. */
export const nextSchedule = () => (s.items || []).filter((x) => x.enabled && x.next && Date.parse(x.next) > Date.now()).sort((a, b) => Date.parse(a.next) - Date.parse(b.next))[0] || null;

function took(v) {
  s.items = v.items;
  s.error = '';
  $('schedules-count').textContent = s.items.filter((x) => x.enabled).length || '';
}

/** refreshSchedules reads the list quietly; a runner without schedules just has none. */
export async function refreshSchedules() {
  try { took(await client().list()); } catch (e) { s.error = e.message; s.items ||= null; }
  if (page() === 'schedules') draw();
}

export async function openSchedules(edit = null) {
  showPage('schedules');
  s.edit = edit;
  draw();
  if (!state.settings) await loadSettings(false);
  await refreshSchedules();
}
document.addEventListener('leavepage', (e) => { if (e.detail === 'schedules') s.edit = null; });

const chatName = (id) => state.sessions.find((x) => x.id === id)?.title || 'A chat that is no longer here';
const TONE = { ok: 'ok', failed: 'err', missed: 'warn', cancelled: '' };
const SAY = { ok: 'Worked', failed: 'Failed', missed: 'Missed', cancelled: 'Stopped' };

function rowHTML(x) {
  const open_ = s.openId === x.id, busy = s.busy === x.id;
  const over = x.maxRuns && x.runs >= x.maxRuns;
  const when = words(x.when, { kind: x.event, zone: x.zone });
  const next = x.running ? 'Running now' : x.enabled && x.next ? `Next ${relative(x.next)}` : over ? 'All runs used' : x.enabled ? 'On' : 'Paused';
  return html`<li class="sch ${x.enabled ? '' : 'is-off'}" data-key="${x.id}">
    <div class="sch-row">
      <input type="checkbox" role="switch" class="ui-switch" data-sch="toggle" data-id="${x.id}" aria-label="${x.title}: ${x.enabled ? 'on' : 'paused'}" ${x.enabled ? raw('checked') : ''} ${busy || over ? raw('disabled') : ''}>
      <button type="button" class="sch-main" data-sch="open" data-id="${x.id}" aria-expanded="${String(open_)}">
        <span class="sch-t">${x.title}</span>
        <span class="sch-s">${when}${x.zone && x.zone !== zoneHere && !x.event ? ` (${x.zone.split('/').pop().replace(/_/g, ' ')})` : ''} · ${next}</span></button>
      ${x.last ? html`<span class="badge2 ${TONE[x.last.status] || ''}" title="${x.last.text}">${SAY[x.last.status]}${x.last.at ? html` <span class="wide">${relative(x.last.at)}</span>` : ''}</span>` : ''}
      <button type="button" class="icon-btn" data-sch="run" data-id="${x.id}" aria-label="Run ${x.title} now" title="Run now" ${busy || x.running || over ? raw('disabled') : ''}><sol-icon name="play"></sol-icon></button>
    </div>
    ${open_ ? html`<div class="sch-more">
      <p class="sch-prompt">${x.prompt}</p>
      <dl class="pop-facts"><dt>Chat</dt><dd><button type="button" class="linkish" data-sch="chat" data-id="${x.id}">${chatName(x.session)}</button></dd>
        ${x.next && x.enabled ? html`<dt>Next</dt><dd>${new Date(x.next).toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })}</dd>` : ''}
        <dt>Limit</dt><dd>${x.perDay === 1 ? 'Once a day at most' : `${x.perDay} times a day at most`}${x.maxRuns ? `, ${x.runs} of ${x.maxRuns} runs used` : ''}</dd>
        ${x.conditional ? html`<dt>Ends</dt><dd>When its check comes true</dd>` : ''}
        ${x.model ? html`<dt>Model</dt><dd>${x.model}</dd>` : ''}</dl>
      ${x.history.length ? html`<p class="pop-label">History</p><ul class="sch-hist">${x.history.slice(0, 8).map((h) => html`<li><span class="dot ${h.status === 'ok' ? 'dot-ok' : ['failed', 'missed'].includes(h.status) ? 'dot-bad' : ''}" aria-hidden="true"></span><span>${h.text}</span><time class="why">${h.at ? relative(h.at) : ''}</time></li>`)}</ul>` : ''}
      <div class="row-actions">${x.running ? html`<button type="button" class="mini" data-sch="stop" data-id="${x.id}">Stop this run</button>` : ''}
        ${x.conditional ? '' : html`<button type="button" class="mini" data-sch="edit" data-id="${x.id}">Edit</button>`}
        <button type="button" class="mini mini-no" data-sch="remove" data-id="${x.id}">Delete</button></div></div>` : ''}
  </li>`;
}

const chats = () => state.sessions.filter((x) => !x.archived && !x.chat_parent);

function formHTML(e) {
  const f = { ...fromWhen(e.when), ...e.fields }, sel = (v, want) => (v === want ? raw('selected') : '');
  const cur = e.session || state.cur || chats()[0]?.id || '';
  const list = chats();
  return html`<form class="sch-form" data-key="form" data-sch-form autocomplete="off">
    <h2>${e.id ? 'Edit schedule' : 'New schedule'}</h2>
    <label class="cf-field">What should happen<textarea name="prompt" rows="3" maxlength="4096" required placeholder="Summarise what changed in my projects and what needs me today">${e.prompt || ''}</textarea></label>
    <div class="sch-when">
      <label class="cf-field">When<select class="select" name="repeat">
        ${[['daily', 'Every day'], ['weekdays', 'Weekdays'], ['weekly', 'Once a week'], ['every', 'Every few hours'], ['once', 'Once'], ['event', 'When something happens'], ['cron', 'Cron line']].map(([v, t]) => html`<option value="${v}" ${sel(e.event ? 'event' : f.repeat, v)}>${t}</option>`)}</select></label>
      <label class="cf-field" data-for="weekly">On<select class="select" name="day">${['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'].map((d, i) => html`<option value="${i}" ${sel(f.day || '1', String(i))}>${d}</option>`)}</select></label>
      <label class="cf-field" data-for="once">Date<input type="date" name="date" value="${f.date || ''}"></label>
      <label class="cf-field" data-for="daily weekdays weekly once">At<input type="time" name="time" value="${f.time || '07:00'}"></label>
      <label class="cf-field" data-for="every">Every<span class="sch-every"><input type="number" name="every" min="1" max="99" value="${f.every || 6}"><select class="select" name="unit" aria-label="Unit"><option value="h" ${sel(f.unit || 'h', 'h')}>hours</option><option value="m" ${sel(f.unit, 'm')}>minutes</option></select></span></label>
      <label class="cf-field" data-for="cron">Five fields<input name="cron" class="mono" placeholder="0 7 * * 1-5" value="${f.cron || ''}"></label>
      <label class="cf-field" data-for="event">Event name<input name="event" class="mono" placeholder="pass_complete" pattern="[a-zA-Z0-9_\\-.]+" value="${e.event || ''}"></label>
    </div>
    <label class="cf-field">In this chat<select class="select" name="session" required ${e.id ? raw('disabled') : ''}>${!list.length ? html`<option value="">Start a chat first</option>` : ''}${list.map((c) => html`<option value="${c.id}" ${sel(cur, c.id)}>${c.title || 'Untitled'}${modeOf(c) === 'coder' ? ' (Coder)' : ''}</option>`)}</select></label>
    <details class="ui-fold sch-adv"><summary>Time zone and limits</summary>
      <label class="cf-field">Time zone<input name="zone" value="${e.zone || zoneHere}" required></label>
      <label class="cf-field">Runs a day, at most<input type="number" name="perDay" min="1" max="24" value="${e.perDay || (f.repeat === 'every' ? 24 : 1)}"></label></details>
    <p class="why">It runs in that chat with the chat's own tools and access, even while you are away, and uses your model.</p>
    <p class="notice t-err" role="alert" ${s.notice ? '' : raw('hidden')}>${s.notice}</p>
    <div class="row-actions"><button type="submit" class="mini mini-go" ${s.busy ? raw('disabled') : ''}>${e.id ? 'Save' : 'Turn on'}</button><button type="button" class="mini" data-sch="close">Cancel</button></div>
  </form>`;
}

function showFields(f) {
  const v = f.elements.repeat.value;
  for (const l of f.querySelectorAll('[data-for]')) { const on = l.dataset.for.split(' ').includes(v); l.hidden = !on; for (const i of l.querySelectorAll('input, select')) i.disabled = !on; }
}

export function draw() {
  const el = $('schedules-body');
  const list = [...(s.items || [])].sort((a, b) => Number(b.enabled) - Number(a.enabled) || (Date.parse(a.next) || 9e15) - (Date.parse(b.next) || 9e15));
  const at = document.activeElement?.closest?.('#schedules-body form') ? null : s.edit;
  if (s.edit && !at && el.querySelector('[data-sch-form]')) return; // someone is typing in it
  patch(el, html`${s.edit ? formHTML(s.edit) : ''}
    ${s.error ? html`<div class="notice t-err" role="alert" data-key="err">${s.error} <button type="button" class="linkish" data-sch="again">Try again</button></div>` : ''}
    ${s.items === null && !s.error ? html`<p class="quiet-line" data-key="load">Reading the schedules…</p>` : ''}
    ${s.items?.length ? html`<ul class="sch-list" data-key="list">${list.map(rowHTML)}</ul>` : ''}
    ${s.items && !s.items.length && !s.edit ? html`<div class="blank" data-key="blank"><sol-icon name="clock"></sol-icon><p><strong>Nothing is scheduled</strong></p><p class="why">Make one here, or say it in a chat: “every weekday at 7, tell me what needs me today”.</p><button type="button" class="mini mini-go" data-sch="new">New schedule</button></div>` : ''}
    <details class="ui-fold sch-daily" data-key="daily"><summary>Daily planning check</summary><div data-daily data-keep></div></details>`);
  const f = el.querySelector('[data-sch-form]');
  if (f) showFields(f);
}

async function run(id, fn, done) {
  if (s.busy) return;
  s.busy = id || 'form';
  s.notice = '';
  draw();
  try { took(await fn()); if (done) toast(done); }
  catch (e) { if (s.edit) s.notice = e.message; else { toast(e.message, { kind: 'error' }); } s.busy = ''; draw(); return false; }
  s.busy = '';
  draw();
  return true;
}

$('schedules-btn').addEventListener('click', () => openSchedules());
$('schedule-new').addEventListener('click', () => { s.edit = { when: '' }; s.notice = ''; draw(); $('schedules-body').querySelector('[name=prompt]')?.focus(); });

const body = $('schedules-body');
body.addEventListener('toggle', (e) => {
  const d = e.target.closest?.('.sch-daily');
  if (d?.open && !d._on && state.settings) { d._on = true; planningPanel(d.querySelector('[data-daily]'), state.settings); }
}, true);
body.addEventListener('change', (e) => {
  const f = e.target.closest('[data-sch-form]');
  if (f) { if (e.target.name === 'repeat') { showFields(f); if (e.target.value === 'every') f.elements.perDay.value = 24; } return; }
  const t = e.target.closest('[data-sch="toggle"]');
  if (!t) return;
  const x = s.items.find((i) => i.id === t.dataset.id);
  if (x) run(x.id, () => (x.enabled ? client().pause(x) : client().resume(x)));
});
body.addEventListener('click', (e) => {
  const b = e.target.closest('[data-sch]');
  if (!b || b.dataset.sch === 'toggle') return;
  const x = s.items?.find((i) => i.id === b.dataset.id), c = client();
  switch (b.dataset.sch) {
    case 'open': s.openId = s.openId === x.id ? '' : x.id; draw(); break;
    case 'run': run(x.id, () => c.runNow(x), 'Started. It reports in its chat.'); break;
    case 'stop': run(x.id, () => c.cancelRun(x)); break;
    case 'chat': if (state.sessions.some((i) => i.id === x.session)) { showPage('chat'); open(x.session); } break;
    case 'edit': s.edit = { ...x }; s.notice = ''; draw(); body.querySelector('[name=prompt]')?.focus(); $('schedules-body').parentElement.scrollTop = 0; break;
    case 'remove': if (confirm(`Delete “${x.title}”? Its history goes too.`)) run(x.id, () => c.remove(x), 'Deleted.'); break;
    case 'close': s.edit = null; draw(); break;
    case 'new': $('schedule-new').click(); break;
    case 'again': refreshSchedules(); break;
  }
});
body.addEventListener('submit', async (e) => {
  const f = e.target.closest('[data-sch-form]');
  if (!f) return;
  e.preventDefault();
  const v = Object.fromEntries(new FormData(f)), was = s.edit;
  let when = '';
  try { when = v.repeat === 'event' ? '' : toWhen(v); if (v.repeat === 'event' && !v.event) throw new Error('Name the event.'); }
  catch (err) { s.notice = err.message; const n = f.querySelector('[role=alert]'); n.textContent = s.notice; n.hidden = false; return; }
  const q = { session: was.session && was.id ? was.session : v.session, prompt: v.prompt.trim(), when, zone: v.zone.trim(), event: v.repeat === 'event' ? v.event : '', perDay: v.perDay };
  // Keep what was typed if the runner says no.
  s.edit = { ...was, ...q, fields: v };
  f.querySelector('[type=submit]').focus();
  document.activeElement.blur();
  const x = was.id && s.items.find((i) => i.id === was.id);
  if (await run('', () => (x ? client().edit(x, q) : client().create(q)), x ? 'Saved.' : `On. ${words(when, { kind: q.event, zone: q.zone })}.`)) { s.edit = null; draw(); }
});
