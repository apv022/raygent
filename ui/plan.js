// The strip above the composer: the objective, the step in hand and counted progress, one line
// that opens into the checklist. Under it, messages waiting to be sent when the work is done.
import { resumeWork } from '/api-live.js';
import { patch } from '/dom.js';
import { sendFollowUp } from '/composer.js';
import { fmtSpan } from '/lib.js';
import { html } from '/sol.js';
import { $, $text, fail, info, state } from '/state.js';

const n = (x) => Number(x || 0).toLocaleString();
const MARK = { done: '✓', active: '', blocked: '!', dropped: '–', open: '' };

/** planLine is the one-line reading of a plan: what is being done and how far it is. */
export function planLine(plan) {
  const items = (plan.items || []).filter((i) => i.status !== 'dropped'), b = plan.batch;
  const done = items.filter((i) => i.status === 'done').length;
  const at = items.find((i) => i.status === 'active') || items.find((i) => i.status === 'blocked') || items.find((i) => i.status === 'open');
  const counted = b && b.total > 0;
  const share = counted ? (b.done + (b.failed || 0) + (b.skipped || 0) >= b.total ? 1 : b.done / b.total) : items.length ? done / items.length : 0;
  return { count: counted ? `${n(b.done)} / ${n(b.total)}` : items.length ? `${done} / ${items.length}` : '', text: at?.text || plan.objective || '', share, step: items.length ? `Step ${Math.min(items.length, done + 1)} of ${items.length}` : '' };
}

export function renderPlan() {
  const el = $('plan-strip'), tl = state.tl, plan = tl.lastSeq > 0 ? tl.plan : info()?.plan;
  const st = tl.lastSeq > 0 ? tl.state : info()?.state;
  const paused = st === 'paused', running = st === 'running' || st === 'confirming';
  // A finished plan leaves with its task; the outcome line in the chat has the summary.
  const show = !!state.cur && !state.libChat && !!plan && !!(plan.items?.length || plan.batch) && (running || paused || ['blocked', 'partial'].includes(plan.outcome));
  el.hidden = !show;
  if (!show) return;
  const p = planLine(plan), b = plan.batch, open = state.planOpen;
  const tone = paused ? 'paused' : plan.outcome === 'blocked' ? 'blocked' : plan.outcome === 'partial' ? 'partial' : 'live';
  patch(el, html`<section class="plan" data-tone="${tone}" aria-label="Plan">
    <button type="button" class="plan-line" data-plan-toggle aria-expanded="${String(!!open)}" aria-controls="plan-body">
      <span class="ring" data-var-share="${p.share.toFixed(3)}" aria-hidden="true"></span>
      ${p.count ? html`<span class="plan-n">${p.count}</span>` : ''}
      <span class="plan-t">${paused ? 'Paused' + (plan.blocker ? ' · ' + plan.blocker : '') : tone === 'blocked' ? 'Blocked · ' + (plan.blocker || p.text) : p.text}</span>
      ${running && tl.started ? html`<time class="plan-e" data-since="${tl.started}">${fmtSpan(Date.now() - Date.parse(tl.started))}</time>` : ''}
      <sol-icon name="chevron-down"></sol-icon></button>
    ${paused ? html`<button type="button" class="mini mini-go" data-resume>Continue</button>` : ''}
    ${open ? html`<div id="plan-body" class="plan-body">
      <p class="plan-goal">${plan.objective}</p>
      ${b ? html`<div class="plan-bar" role="progressbar" aria-valuemin="0" aria-valuemax="${b.total}" aria-valuenow="${b.done}" aria-label="Progress"><span data-var-share="${(b.done / (b.total || 1)).toFixed(4)}"></span></div>
        <p class="plan-counts">${n(b.done)} done${b.failed ? html` · <span class="t-stop">${n(b.failed)} failed</span>` : ''}${b.skipped ? ` · ${n(b.skipped)} skipped` : ''} · ${n(Math.max(0, b.total - b.done - (b.failed || 0) - (b.skipped || 0)))} left</p>` : ''}
      <ol class="steps">${(plan.items || []).map((i) => html`<li data-status="${i.status}"><span class="step-m" aria-hidden="true">${MARK[i.status] ?? ''}</span>
        <span><span class="step-t">${i.text}</span><span class="sr-only">, ${i.status}</span>${i.evidence ? html`<span class="step-e">${i.evidence}</span>` : ''}</span></li>`)}</ol>
      ${plan.criteria?.length ? html`<p class="plan-goal">Done when</p><ul class="plan-crit">${plan.criteria.map((c) => html`<li>${c}</li>`)}</ul>` : ''}</div>` : ''}
  </section>`);
}

let resuming = false;
document.addEventListener('click', async (e) => {
  if (e.target.closest('[data-plan-toggle]')) { state.planOpen = !state.planOpen; renderPlan(); return; }
  const r = e.target.closest('[data-resume]');
  if (!r || resuming || !state.cur) return;
  resuming = true;
  const id = state.cur;
  try {
    await resumeWork(id);
  } catch (err) {
    // A runner without the control still continues on any message.
    if (err.missing) await sendFollowUp(id, 'Continue.').catch(fail); else fail(err);
  } finally { resuming = false; }
});

// ---------- send when this is done ----------
// These stay in this tab, for this chat, until the running task ends; then they go one at a time.

const keyOf = (id) => 'raygent.queue.' + id;
const read = (id) => { try { const q = JSON.parse(sessionStorage.getItem(keyOf(id)) || '[]'); return Array.isArray(q) ? q : []; } catch { return []; } };
const write = (id, q) => { try { if (q.length) sessionStorage.setItem(keyOf(id), JSON.stringify(q)); else sessionStorage.removeItem(keyOf(id)); } catch { /* the draft is still in the box */ } };

export function queueMessage(id, text) { write(id, [...read(id), text]); renderQueue(); }

export function renderQueue() {
  const el = $('queue'), q = state.cur ? read(state.cur) : [];
  el.hidden = !q.length;
  if (!q.length) return;
  patch(el, html`${q.map((t, i) => html`<div class="queued" data-key="q${i}"><sol-icon name="clock"></sol-icon><span class="queued-t">${t}</span>
    <button type="button" class="linkish" data-queue="now" data-i="${i}">Send now</button>
    <button type="button" class="icon-btn" data-queue="edit" data-i="${i}" aria-label="Edit this message"><sol-icon name="edit"></sol-icon></button>
    <button type="button" class="icon-btn" data-queue="drop" data-i="${i}" aria-label="Remove this message"><sol-icon name="close"></sol-icon></button></div>`)}`);
}

let flushing = false;
/** flushQueue sends the next waiting message once the chat is idle. */
export async function flushQueue() {
  const id = state.cur, st = state.tl.state;
  if (flushing || !id || state.sending || state.tl.lastSeq === 0 || st === 'running' || st === 'confirming') return;
  const q = read(id);
  if (!q.length) return;
  flushing = true;
  write(id, q.slice(1));
  renderQueue();
  try { await sendFollowUp(id, q[0]); }
  catch (e) { write(id, [q[0], ...read(id)]); renderQueue(); fail(e); }
  finally { setTimeout(() => { flushing = false; }, 1500); }
}

$('queue').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-queue]');
  if (!b || !state.cur) return;
  const id = state.cur, q = read(id), [t] = q.splice(+b.dataset.i, 1);
  write(id, q);
  renderQueue();
  if (b.dataset.queue === 'edit') { $text.value = t; $text.dispatchEvent(new Event('input')); $text.focus(); }
  if (b.dataset.queue === 'now') { try { await sendFollowUp(id, t); } catch (err) { write(id, [t, ...read(id)]); renderQueue(); fail(err); } }
});
