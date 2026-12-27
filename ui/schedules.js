// Schedules of the selected runner, across its chats: what runs when, how the last run went, and
// a small form to make one. The runner keeps them and runs them; this page only asks
// (api-schedules.js).
import { placeWords } from '/access.js';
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

const s = { items: null, error: '', busy: '', edit: null, openId: '', history: null, notice: '' };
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

const chatOf = (x) => state.sessions.find((c) => c.id === x.session);
// A schedule keeps the place and level its chat had when it was made. Without one it is from
// before there was a choice, and works in its container.
// A run never does more than its chat may now, so the narrower level is the one shown.
const RANK = ['off', 'read', 'ask', 'full'];
const levelOf = (x) => { const c = chatOf(x)?.access; return c && (!x.access || RANK.indexOf(c) < RANK.indexOf(x.access)) ? c : x.access; };
const whereOf = (x) => `${placeWords({ location: x.location || 'podman', access: levelOf(x) })}${x.node ? ' on ' + x.node : ''}${!x.location ? ', as before' : levelOf(x) !== x.access ? ', as its chat now' : ''}`;
const movable = (x) => { const c = chatOf(x); return !!c?.location && !x.done && (c.location !== x.location || c.access !== x.access); };
const chatName = (x) => state.sessions.find((c) => c.id === x.session)?.title || x.chat || 'A chat that is no longer here';
const TONE = { ok: 'ok', failed: 'err', missed: 'warn' };
const SAY = { ok: 'Worked', failed: 'Failed', missed: 'Missed', cancelled: 'Stopped' };
const sayWhen = (x) => (x.when ? words(x.when, { zone: x.zone }) : x.label || 'No time set');
const day = (t) => new Date(t).toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

function rowHTML(x) {
  const open_ = s.openId === x.id, busy = s.busy === x.id;
  const checks = ['when', 'when_ask', 'when_changed'].includes(x.trigger.type);
  const next = x.running ? 'Running now' : x.done ? 'Finished' : !x.enabled ? 'Paused' : x.next ? `${checks ? 'Looks again' : 'Next'} ${relative(x.next)}` : 'Waiting';
  return html`<li class="sch ${x.enabled ? '' : 'is-off'}" data-key="${x.id}">
    <div class="sch-row">
      <input type="checkbox" role="switch" class="ui-switch" data-sch="toggle" data-id="${x.id}" aria-label="${x.title}: ${x.enabled ? 'on' : x.done ? 'finished' : 'paused'}" ${x.enabled ? raw('checked') : ''} ${busy || x.done ? raw('disabled') : ''}>
      <button type="button" class="sch-main" data-sch="open" data-id="${x.id}" aria-expanded="${String(open_)}">
        <span class="sch-t">${x.title}</span>
        <span class="sch-s">${x.reminder ? html`<sol-icon name="bell"></sol-icon> ` : ''}${sayWhen(x)}${x.zone && x.zone !== zoneHere && x.when ? ` (${x.zone.split('/').pop().replace(/_/g, ' ')})` : ''} · ${next}${x.reminder ? '' : ' · ' + placeWords({ location: x.location || 'podman', access: levelOf(x) })}</span></button>
      ${x.last && SAY[x.last.status] ? html`<span class="badge2 ${TONE[x.last.status] || ''}" title="${x.last.text}">${SAY[x.last.status]}${x.last.at ? html` <span class="wide">${relative(x.last.at)}</span>` : ''}</span>` : ''}
      <button type="button" class="icon-btn" data-sch="run" data-id="${x.id}" aria-label="Run ${x.title} now" title="Run now" ${busy || x.running ? raw('disabled') : ''}><sol-icon name="play"></sol-icon></button>
    </div>
    ${open_ ? html`<div class="sch-more">
      ${x.reason ? html`<p class="notice t-warn">${x.reason[0].toUpperCase() + x.reason.slice(1)}</p>` : ''}
      <p class="sch-prompt">${x.prompt}</p>
      ${x.trigger.command ? html`<pre class="term">${x.trigger.command}</pre>` : ''}
      <dl class="pop-facts"><dt>Chat</dt><dd><button type="button" class="linkish" data-sch="chat" data-id="${x.id}">${chatName(x)}</button></dd>
        ${x.reminder ? '' : html`<dt>Works in</dt><dd>${whereOf(x)} ${movable(x) ? html`<button type="button" class="linkish" data-sch="place" data-id="${x.id}">Use the chat’s: ${placeWords(chatOf(x))}</button>` : ''}</dd>`}
        ${x.next && x.enabled ? html`<dt>Next</dt><dd>${day(x.next)}</dd>` : ''}
        ${x.until ? html`<dt>Until</dt><dd>${day(x.until)}</dd>` : ''}
        ${x.maxRuns ? html`<dt>Runs</dt><dd>${x.runs} of ${x.maxRuns}</dd>` : ''}
        ${x.quiet ? html`<dt>Reports</dt><dd>Only when there is something to say</dd>` : ''}</dl>
      ${s.history?.length ? html`<p class="pop-label">History</p><ul class="sch-hist">${s.history.slice(0, 10).map((h) => html`<li><span class="dot ${h.status === 'ok' ? 'dot-ok' : ['failed', 'missed'].includes(h.status) ? 'dot-bad' : ''}" aria-hidden="true"></span><span>${h.text}</span>${h.at ? html`<time class="why" title="${day(h.at)}">${relative(h.at)}</time>` : ''}</li>`)}</ul>` : ''}
      <div class="row-actions">${x.running ? html`<button type="button" class="mini" data-sch="stop" data-id="${x.id}">Stop this run</button>` : ''}
        <button type="button" class="mini" data-sch="edit" data-id="${x.id}">Edit</button>
        <button type="button" class="mini mini-no" data-sch="remove" data-id="${x.id}">Delete</button></div></div>` : ''}
  </li>`;
}

const chats = () => state.sessions.filter((x) => !x.archived && !x.chat_parent);

const placeNote = (e, id) => {
  const c = state.sessions.find((x) => x.id === id), p = e.id ? e : c;
  return (p?.location ? `Work runs in ${placeWords(p)}${e.id ? '' : ', as that chat does now'}, also while you are away.` : 'Work runs where that chat works, also while you are away.') + ' A reminder uses no model.';
};

function formHTML(e) {
  const f = { ...fromWhen(e.when), ...e.fields }, sel = (v, want) => (v === want ? raw('selected') : '');
  const cur = e.session || state.cur || chats()[0]?.id || '';
  const list = chats(), keep = e.id && !e.when && !e.event;
  const repeat = f.repeat && e.fields ? f.repeat : keep ? 'keep' : e.event ? 'event' : f.repeat;
  return html`<form class="sch-form" data-key="form" data-sch-form autocomplete="off">
    <h2>${e.id ? 'Edit schedule' : 'New schedule'}</h2>
    <div class="sch-kind" role="radiogroup" aria-label="What it does">${[['work', 'Do something'], ['reminder', 'Remind me']].map(([v, t]) => html`<label class="check"><input type="radio" name="kind" value="${v}" ${(v === 'reminder') === !!e.reminder ? raw('checked') : ''}>${t}</label>`)}</div>
    <label class="cf-field">What<textarea name="prompt" rows="2" maxlength="8000" required placeholder="Summarise what changed in my projects and what needs me today">${e.prompt || ''}</textarea></label>
    <div class="sch-when">
      <label class="cf-field">When<select class="select" name="repeat">
        ${[...(keep ? [['keep', e.label || 'As it is']] : []), ['daily', 'Every day'], ['weekdays', 'Weekdays'], ['weekly', 'Once a week'], ['every', 'Every few hours'], ['once', 'Once'], ['event', 'When something happens'], ['cron', 'Cron line']].map(([v, t]) => html`<option value="${v}" ${sel(repeat, v)}>${t}</option>`)}</select></label>
      <label class="cf-field" data-for="weekly">On<select class="select" name="day">${['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'].map((d, i) => html`<option value="${i}" ${sel(f.day || '1', String(i))}>${d}</option>`)}</select></label>
      <label class="cf-field" data-for="once">Date<input type="date" name="date" value="${f.date || ''}"></label>
      <label class="cf-field" data-for="daily weekdays weekly once">At<input type="time" name="time" value="${f.time || '07:00'}"></label>
      <label class="cf-field" data-for="every">Every<span class="sch-every"><input type="number" name="every" min="1" max="99" value="${f.every || 6}"><select class="select" name="unit" aria-label="Unit"><option value="h" ${sel(f.unit || 'h', 'h')}>hours</option><option value="m" ${sel(f.unit, 'm')}>minutes</option></select></span></label>
      <label class="cf-field" data-for="cron">Five fields<input name="cron" class="mono" placeholder="0 7 * * 1-5" value="${f.cron || ''}"></label>
      <label class="cf-field" data-for="event">Event name<input name="event" class="mono" placeholder="pass_complete" pattern="[a-z][a-z0-9_.\\-]*" value="${e.event || ''}"></label>
    </div>
    <label class="cf-field">In this chat<select class="select" name="session" required ${e.id ? raw('disabled') : ''}>${!list.length ? html`<option value="">Start a chat first</option>` : ''}${list.map((c) => html`<option value="${c.id}" ${sel(cur, c.id)}>${c.title || 'Untitled'}${modeOf(c) === 'coder' ? ' (Coder)' : ''}</option>`)}</select></label>
    <details class="ui-fold sch-adv"><summary>Time zone and limits</summary>
      <label class="cf-field">Time zone<input name="zone" value="${e.zone || zoneHere}" required></label>
      <label class="cf-field">Stop after this many runs<input type="number" name="maxRuns" min="1" max="100000" placeholder="No limit" value="${e.maxRuns || ''}"></label>
      <label class="cf-field">Runs a day, at most<input type="number" name="perDay" min="1" max="288" placeholder="288" value="${e.perDay && e.perDay !== 288 ? e.perDay : ''}"></label>
      <label class="check"><input type="checkbox" name="quiet" ${e.quiet ? raw('checked') : ''}>Only report when there is something to say</label></details>
    <p class="why" data-sch-place>${placeNote(e, cur)}</p>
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
  let ok = true;
  try { const v = await fn(); took(v); if (done || v.note) toast(done || v.note); if (id && s.openId === id) await readHistory(id); }
  catch (e) { ok = false; if (s.edit) s.notice = e.message; else toast(e.message, { kind: 'error' }); }
  s.busy = '';
  draw();
  return ok;
}

async function readHistory(id) {
  try { const h = await client().history(id); if (s.openId === id) s.history = h; } catch { /* the row still says how the last run went */ }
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
  if (f) { if (e.target.name === 'repeat') showFields(f); if (e.target.name === 'session') f.querySelector('[data-sch-place]').textContent = placeNote({}, e.target.value); return; }
  const t = e.target.closest('[data-sch="toggle"]');
  if (!t) return;
  const x = s.items.find((i) => i.id === t.dataset.id);
  if (x) run(x.id, () => (x.enabled ? client().pause(x.id) : client().resume(x.id)));
});
body.addEventListener('click', (e) => {
  const b = e.target.closest('[data-sch]');
  if (!b || b.dataset.sch === 'toggle') return;
  const x = s.items?.find((i) => i.id === b.dataset.id), c = client();
  switch (b.dataset.sch) {
    case 'open': s.openId = s.openId === x.id ? '' : x.id; s.history = null; draw(); if (s.openId) readHistory(x.id).then(draw); break;
    case 'run': run(x.id, () => c.runNow(x.id)); break;
    case 'stop': run(x.id, () => c.cancelRun(x.id)); break;
    case 'chat': if (state.sessions.some((i) => i.id === x.session)) { showPage('chat'); open(x.session); } break;
    case 'place': run(x.id, () => c.place(x.id)); break;
    case 'edit': s.edit = { ...x, event: x.trigger.event || '' }; s.notice = ''; draw(); body.querySelector('[name=prompt]')?.focus(); $('schedules-body').parentElement.scrollTop = 0; break;
    case 'remove': if (confirm(`Delete “${x.title}”? Its history goes too.`)) run(x.id, () => c.remove(x.id)); break;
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
  try { when = ['event', 'keep'].includes(v.repeat) ? '' : toWhen(v); if (v.repeat === 'event' && !v.event) throw new Error('Name the event.'); }
  catch (err) { s.notice = err.message; const n = f.querySelector('[role=alert]'); n.textContent = s.notice; n.hidden = false; return; }
  const q = { session: was.session && was.id ? was.session : v.session, prompt: v.prompt.trim(), when, zone: v.zone.trim(), event: v.repeat === 'event' ? v.event : '', perDay: v.perDay, maxRuns: v.maxRuns, quiet: !!v.quiet, reminder: v.kind === 'reminder', title: was.title && v.prompt.trim() === was.prompt ? was.title : '' };
  // Keep what was typed if the runner says no.
  s.edit = { ...was, ...q, fields: v };
  f.querySelector('[type=submit]').focus();
  document.activeElement.blur();
  if (await run('', () => (was.id ? client().edit(was.id, q) : client().create(q)), was.id ? 'Saved.' : '')) { s.edit = null; draw(); }
});
