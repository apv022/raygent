// The conversation: prompts, replies, tool cards, approvals, notices and offers.
import { LOCATION } from '/access.js';
import { ansi, tailOf } from '/ansi.js';
import { answerOffer } from '/api-live.js';
import { artifactCard } from '/canvas.js';
import { curMode, open } from '/chat.js';
import { useProject } from '/coder.js';
import { autosize, sendFollowUp } from '/composer.js';
import { diffHTML } from '/diff.js';
import { patch } from '/dom.js';
import { bytes, renderFiles } from '/files.js';
import { homeHTML } from '/home.js';
import { toast } from '/kit/kit.js';
import {
  answerLabel, artifactSegments, callSummary, clock, fileSize, fmtClock, fmtMillis, fmtSpan, markdown,
  publicLink, splitAttachments, unspoken, usageLine
} from '/lib.js';
import { openLog, openProcess } from '/processes.js';
import { readKey, readReply, reader } from '/readaloud.js';
import { openSchedules } from '/schedules.js';
import { call, html, raw, render } from '/sol.js';
import { $, $cancel, $scroll, $text, $timeline, fail, isOpen, state } from '/state.js';
import { describe, facts, group, plainOutput, readsLine } from '/tools.js';
import { dictating } from '/voice.js';
import { handoffHTML } from '/workspace.js';

const SUGGESTIONS = {
  chat: ['Compare two approaches in a table', 'Remind me about something tomorrow', 'Build a wave simulator I can play with'],
  coder: ['Run the tests and fix whatever fails', 'Find every TODO and list them by file', 'Explain how this project is laid out'],
};

let openRev = 0; // counts cards opened and closed, so their turn is drawn again

// turns groups the timeline as a conversation: each prompt, then the reply's pieces, with
// runs of tool calls folded into one activity block and the model calls kept for Details.
export function turns(items) {
  const out = [];
  let t = null;
  const newTurn = (user) => { t = { user, parts: [], calls: [], usage: null, outcome: null, tools: 0 }; out.push(t); };
  for (const it of items) {
    if (it.kind === 'model') continue;
    if (it.kind === 'user') { newTurn(it); continue; }
    if (!t) newTurn(null);
    if (it.kind === 'call') { t.calls.push(it); continue; }
    if (it.kind === 'usage') { t.usage = it; continue; }
    if (it.kind === 'outcome') { t.outcome = it; continue; }
    // The plan strip and the offer itself show what these did.
    if (it.kind === 'tool' && ['plan', 'offer'].includes(it.call?.tool) && ['ok', 'running'].includes(it.status)) continue;
    if (it.kind === 'tool') t.tools++;
    const last = t.parts[t.parts.length - 1];
    if (it.kind === 'tool' || (it.kind === 'notice' && it.tone === 'warn')) {
      if (last && last.kind === 'activity') last.items.push(it);
      else t.parts.push({ kind: 'activity', items: [it], key: 'act-' + it.key });
      continue;
    }
    if (it.kind === 'offer') {
      if (last && last.kind === 'offers') last.items.push(it);
      else t.parts.push({ kind: 'offers', items: [it], key: 'of-' + it.key });
      continue;
    }
    t.parts.push(it);
  }
  return out;
}

const near = () => $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 80;
const showJump = () => { $('jump').hidden = !state.cur || near() || $scroll.hidden || !$scroll.clientHeight; };
$scroll.addEventListener('scroll', showJump, { passive: true });
$('jump').addEventListener('click', () => { $scroll.scrollTop = $scroll.scrollHeight; showJump(); });

const revOf = (p) => (p.items ? p.items.map((i) => i.key + ':' + i.rev).join() : p.key + ':' + p.rev);

export function renderTimeline(forceBottom) {
  renderAsk();
  const stick = near(), tl = state.tl;
  renderSuggestions();
  if (!tl.items.length) {
    patch($timeline, html`<div data-key="empty">${state.cur ? html`<p class="quiet-line">Loading…</p>` : homeHTML()}</div>`);
    $timeline._sigs = null;
    showJump();
    return;
  }
  const ts = turns(tl.items), live = tl.running;
  // Only the turns that changed are drawn again: a long chat costs no more than its last turn.
  const sigs = ts.map((t, i) => {
    const last = i === ts.length - 1;
    return [t.user?.key, t.user?.rev, t.parts.map(revOf).join(';'), t.calls.length, t.outcome?.key, openRev, !!state.libChat, reader.key === readKey(i),
      last && [live, tl.state, tl.step, tl.plan?.outcome, state.online].join(), t.parts.some((p) => p.kind === 'artifact') && state.canvas?.id, t.parts.some((p) => p.kind === 'confirm') && [...state.busy].join()].join('|');
  });
  const old = $timeline._sigs && $timeline.firstElementChild?.dataset.key === 't0' ? $timeline._sigs : [];
  if (!old.length) $timeline.replaceChildren();
  ts.forEach((t, i) => {
    let el = $timeline.children[i];
    if (!el || el.dataset.key !== 't' + i) { el = document.createElement('section'); el.className = 'turn'; el.dataset.key = 't' + i; $timeline.insertBefore(el, $timeline.children[i] || null); }
    if (old[i] === sigs[i]) return;
    patch(el, turnHTML(t, i, i === ts.length - 1, live));
  });
  while ($timeline.children.length > ts.length && $timeline.children[ts.length].dataset.key !== 'end') $timeline.children[ts.length].remove();
  let end = $timeline.children[ts.length];
  if (!end) { end = document.createElement('div'); end.dataset.key = 'end'; $timeline.append(end); }
  patch(end, html`${!live && curMode() === 'coder' ? handoffHTML() : ''}`);
  $timeline._sigs = sigs;
  if (forceBottom || stick) $scroll.scrollTop = $scroll.scrollHeight;
  showJump();
}

function turnHTML(t, i, last, live) {
  const tl = state.tl, now = last && live;
  const text = t.parts.filter((p) => p.kind === 'assistant').map((p) => p.text).join('\n\n');
  const said = t.user ? unspoken(t.user.text) : null;
  return html`${said ? userHTML(said.text, said.spoken) : ''}
    <div class="reply">
      ${t.parts.map((p, k) => partHTML(p, now && k === t.parts.length - 1))}
      ${now ? workingHTML(t) : ''}
      ${!now && t.outcome ? outcomeHTML(t, last) : ''}
      ${!now && (text || t.calls.length || t.tools) ? html`<div class="msg-actions">
        ${text ? html`<button type="button" class="act" data-copy-text="${text}" aria-label="Copy" title="Copy"><sol-icon name="copy"></sol-icon></button>
          <button type="button" class="act" data-read="${i}" aria-label="${reader.key === readKey(i) ? 'Stop reading' : 'Read aloud'}" aria-pressed="${String(reader.key === readKey(i))}"><sol-icon name="${reader.key === readKey(i) ? 'pause' : 'play'}"></sol-icon></button>` : ''}
        ${said ? html`${!state.libChat ? html`<button type="button" class="act" data-retry="${said.text}" aria-label="Retry" title="Send the same message again"><sol-icon name="refresh"></sol-icon></button>` : ''}
          <button type="button" class="act" data-edit="${said.text}" aria-label="Edit and send again" title="Edit and send again"><sol-icon name="edit"></sol-icon></button>` : ''}
        ${t.calls.length ? html`<details class="details" data-key="det-${i}" ${isOpen('det-' + i)}><summary>Details</summary>${state.open.has('det-' + i) ? detailsHTML(t) : ''}</details>` : ''}
        ${t.user?.time ? html`<time class="turn-time">${clock(t.user.time)}</time>` : ''}
      </div>` : ''}
    </div>`;
}

// userHTML shows a prompt with its attached files as files, not as pasted text.
function userHTML(prompt, spoken = false) {
  const { files, text } = splitAttachments(prompt);
  return html`<div class="msg-user">
    ${spoken ? html`<span class="spoken-tag">Spoken</span>` : ''}
    ${files.length ? html`<div class="sent-files">${files.map((f) => html`<span class="file-pill" title="${f.name}"><sol-icon name="file"></sol-icon><span>${f.name}</span><span class="file-size">${fileSize(bytes(f.text))}</span></span>`)}</div>` : ''}
    ${text ? html`<div class="bubble">${text}</div>` : ''}
  </div>`;
}

function renderSuggestions() {
  const box = $('suggest'), show = !state.cur && !$text.value.trim() && !state.files.length;
  box.hidden = !show;
  if (show && box.dataset.mode !== state.mode) {
    box.dataset.mode = state.mode;
    render(box, html`${SUGGESTIONS[state.mode].map((x) => html`<button type="button" class="suggestion" data-example="${x}">${x}</button>`)}`);
  }
}
$text.addEventListener('input', () => { if (!state.cur) renderSuggestions(); });

function partHTML(p, streaming) {
  switch (p.kind) {
    case 'assistant': return assistantHTML(p.text, p.key);
    case 'reasoning': return html`<details class="thought" data-key="${p.key}" ${isOpen(p.key)}><summary>${streaming ? html`Thinking<span class="thought-now">${lastLine(p.text)}</span>` : 'Thought'}</summary>${state.open.has(p.key) ? html`<div class="md">${raw(markdown(p.text))}</div>` : ''}</details>`;
    case 'activity': return activityHTML(p);
    case 'offers': return offersHTML(p);
    case 'confirm': return confirmHTML(p);
    case 'quiet': return html`<p class="quiet" data-key="${p.key}"><sol-icon name="${p.what === 'retry' ? 'refresh' : 'arrow-down'}"></sol-icon><span>${p.text}${p.n > 1 ? html` <span class="quiet-n">×${p.n}</span>` : ''}</span></p>`;
    case 'event': return eventHTML(p);
    case 'notice': return noticeHTML(p);
    case 'artifact': return artifactCard(p.ref);
    default: return html``;
  }
}

const lastLine = (t) => { const l = t.trim().split('\n').filter(Boolean).pop() || ''; return l.length > 120 ? '…' + l.slice(-118) : l; };

function noticeHTML(p) {
  if (p.pending) return html`<div class="msg-user is-waiting" data-key="${p.key}"><div class="bubble">${p.pending}</div><span class="spoken-tag">Sent. It reads this at its next step.</span></div>`;
  if (p.tone === 'err' && /^cancell?ed\.?$/i.test(p.text)) return '';
  return html`<p class="notice t-${p.tone || 'plain'}" data-key="${p.key}">${p.text}
    ${p.retry ? html`<button type="button" class="linkish" data-edit="${p.retry}">Review and resend</button>` : ''}</p>`;
}

// assistantHTML shows a reply with the artifact blocks it writes folded away: the saved
// artifact gets its own card, so only a short "Writing …" line shows while one streams.
function assistantHTML(text, key) {
  const previews = {remaining: 4};
  const segs = artifactSegments(text);
  if (segs.length === 1 && segs[0].kind === 'text') return html`<div class="md" data-key="${key}">${raw(markdown(text, previews))}</div>`;
  return html`${segs.map((s) => {
    if (s.kind === 'text') return s.text.trim() ? html`<div class="md">${raw(markdown(s.text, previews))}</div>` : '';
    return s.done ? '' : html`<p class="art-writing"><sol-icon name="${s.type === 'html' ? 'grid' : 'file'}"></sol-icon>Writing ${s.title}…</p>`;
  })}`;
}

// ---------- tool cards ----------

const SHOWN = 4; // cards of one run that stay in view; the earlier ones fold into a line
const toolItem = (key) => state.tl.items.find((i) => i.key === key);

function activityHTML(p) {
  const cards = group(p.items);
  const cut = cards.length > SHOWN + 1 ? cards.length - SHOWN : 0;
  const saveFailed = p.items.some(t => t.call?.tool === 'skill_save' && ['denied','error'].includes(t.status));
  const early = cards.slice(0, cut), bad = early.flatMap((c) => c.items).filter((i) => ['error', 'denied'].includes(i.status)).length, k = p.key + '-early';
  return html`${saveFailed ? html`<p class="notice t-warn">Skill save failed. See the tool result below.</p>` : ''}<div class="activity" data-key="${p.key}">
    ${cut ? html`<details class="tool early" data-key="${k}" ${isOpen(k)}><summary><span class="tc-i"><sol-icon name="more"></sol-icon></span><span class="tc-v">${early.flatMap((c) => c.items).length} earlier steps</span>${bad ? html`<span class="tc-x t-stop">${bad} failed</span>` : ''}<span class="tc-c"></span></summary>
      ${state.open.has(k) ? html`<div class="tool-more">${early.map(cardHTML)}</div>` : ''}</details>` : ''}
    ${cards.slice(cut).map(cardHTML)}</div>`;
}

function cardHTML(g) {
  if (g.items.length === 1) return g.items[0].kind === 'tool' ? toolHTML(g.items[0]) : html`<p class="notice t-warn">${g.items[0].text}</p>`;
  const running = g.items.some((i) => i.status === 'running'), failed = g.items.filter((i) => i.status === 'error').length;
  return html`<details class="tool" data-key="${g.key}" ${isOpen(g.key)}>
    <summary>${iconOf(running ? 'running' : 'ok', 'read')}<span class="tc-v">${readsLine(g.items)}</span>
      <span class="tc-t tc-names">${[...new Set(g.items.map((i) => describe(i).title.split('/').pop()).filter(Boolean))].join(', ')}</span>
      ${failed ? html`<span class="tc-x t-stop">${failed} failed</span>` : ''}<span class="tc-c"></span></summary>
    ${state.open.has(g.key) ? html`<div class="tool-more">${g.items.map(toolHTML)}</div>` : ''}</details>`;
}

const ICON = { shell: 'chevron', diff: 'edit', read: 'file', web: 'globe', other: 'bolt' };
function iconOf(status, type) {
  if (status === 'running') return html`<span class="tc-i"><span class="spin" aria-label="Running"></span></span>`;
  const bad = status === 'error' || status === 'denied';
  return html`<span class="tc-i ${bad ? 't-stop' : ''}"><sol-icon name="${bad ? (status === 'denied' ? 'lock' : 'alert') : ICON[type]}" ${bad ? raw('aria-label="Failed"') : ''}></sol-icon></span>`;
}

function toolHTML(it) {
  const d = describe(it), running = it.status === 'running', show = state.open.has(it.key);
  const peek = running && !show && it.live ? lastLine(ansi(tailOf(it.live, 400)).text) : '';
  return html`<details class="tool s-${it.status}" data-key="${it.key}" ${isOpen(it.key)}>
    <summary>${iconOf(it.status, d.type)}<span class="tc-v">${d.verb}</span>
      <span class="tc-t ${d.mono ? 'mono' : ''}">${d.title}</span>
      ${d.range ? html`<span class="tc-x">${d.range}</span>` : ''}
      ${d.type === 'diff' && (d.added || d.removed) ? html`<span class="tc-x"><span class="t-add">+${d.added}</span> <span class="t-stop">−${d.removed}</span></span>` : ''}
      ${it.status === 'denied' ? html`<span class="tc-x t-stop">refused</span>` : ''}
      ${it.result?.interrupted ? html`<span class="tc-x t-stop">interrupted</span>` : ''}
      ${d.exit ? html`<span class="tc-x t-stop">exit ${d.exit}</span>` : it.status === 'error' && d.exit === null ? html`<span class="tc-x t-stop">failed</span>` : ''}
      ${running && it.since ? html`<time class="tc-x" data-since="${it.since}">${fmtClock(Date.now() - Date.parse(it.since))}</time>` : d.ms >= 1000 ? html`<span class="tc-x">${fmtMillis(d.ms)}</span>` : ''}
      <span class="tc-c"></span></summary>
    ${show ? html`<div class="tool-body">${bodyHTML(it, d)}</div>` : ''}</details>
    ${peek ? html`<p class="tool-peek mono" data-key="pk-${it.key}">${peek}</p>` : ''}`;
}

function bodyHTML(it, d) {
  const r = it.result, running = it.status === 'running', why = it.decision, denied = it.status === 'denied';
  const text = r ? String(r.output || '').replace(/\n?\[exit(?: code)? -?\d+\]\s*$/, '') : tailOf(it.live || '', 24000);
  const long = d.command && (d.command.includes('\n') || d.command.length > 80);
  const files = d.files || [];
  return html`
    ${denied && why?.reason ? html`<p class="refusal">${why.reason}</p>` : ''}
    ${d.type === 'shell' ? html`<div class="termbox">
        ${long ? html`<div class="term-cmd"><pre>${d.command}</pre><button type="button" class="icon-btn" data-copy-cmd="${it.key}" aria-label="Copy the command"><sol-icon name="copy"></sol-icon></button></div>` : ''}
        ${denied ? '' : html`<pre class="term" data-tail tabindex="0" aria-label="Output">${text ? raw(ansi(text).html) : html`<span class="a-d">${running ? 'No output yet' : 'No output'}</span>`}</pre>`}</div>`
    : d.type === 'diff' && files.some((f) => f.rows.length) ? html`${files.map((f) => html`${files.length > 1 ? html`<p class="diff-name mono">${f.path}</p>` : ''}${raw(diffHTML(f.rows))}`)}${r?.is_error ? html`<pre class="term">${raw(ansi(text).html)}</pre>` : ''}`
    : html`${d.type === 'other' ? factsHTML(it.call) : ''}
        ${text ? html`<pre class="term" ${running ? raw('data-tail') : ''} tabindex="0" aria-label="Result">${raw(ansi(text).html)}</pre>` : r ? html`<p class="why">No output</p>` : ''}`}
    <div class="tool-foot">
      ${r?.truncated ? html`<span class="why">Shortened for the model.</span>` : running && it.liveBytes > 24000 ? html`<span class="why">Showing the end of ${fileSize(it.liveBytes)}.</span>` : ''}
      ${why?.action && why.action !== 'allow' && why.rules?.length ? html`<span class="why">Rule ${why.rules.join(', ')}</span>` : ''}
      <span class="grow"></span>
      ${r && (r.truncated || (it.liveBytes || 0) > 24000) && it.call.id && !state.libChat ? html`<button type="button" class="linkish" data-log="${it.key}">Full log</button>` : ''}
      ${text ? html`<button type="button" class="linkish" data-copy-out="${it.key}">Copy output</button>` : ''}</div>`;
}

const factsHTML = (call, but = '') => { const rows = facts(call).filter(([k]) => k !== but || !but); return rows.length ? html`<dl class="facts">${rows.map(([k, v]) => html`<dt>${k}</dt><dd>${v}</dd>`)}</dl>` : ''; };

// ---------- the line at the end ----------

function workingHTML(t) {
  const tl = state.tl, last = t.parts[t.parts.length - 1];
  if (tl.state === 'confirming') return html`<p class="working" data-key="working"><span class="dot dot-wait"></span>Waiting for your answer</p>`;
  const it = last?.kind === 'activity' ? last.items.findLast((i) => i.status === 'running') : null;
  const what = !state.online ? 'Reconnecting' : it ? null : last?.kind === 'assistant' ? 'Writing' : last?.kind === 'reasoning' ? 'Thinking' : 'Working';
  if (it) return ''; // the running card says it
  return html`<p class="working" data-key="working" role="status"><span class="spin" aria-hidden="true"></span>${what}${tl.started ? html`<time data-since="${tl.started}">${fmtClock(Date.now() - Date.parse(tl.started))}</time>` : ''}</p>`;
}

const OUTCOME = {
  done: ['check', 'Done'], partial: ['clock', 'Partly done'], blocked: ['lock', 'Blocked'], paused: ['pause', 'Paused'], canceled: ['close', 'Stopped'], failed: ['alert', 'Failed'],
};
function outcomeHTML(t, last) {
  const o = t.outcome, [icon, word] = OUTCOME[o.outcome] || OUTCOME.done;
  // A plain answer needs no verdict; work does.
  if (o.outcome === 'done' && !t.tools && o.ms < 60000) return '';
  if (o.outcome === 'failed') return '';
  const items = last ? (state.tl.plan?.items || []).filter((i) => i.status !== 'dropped') : [];
  const done = items.filter((i) => i.status === 'done').length;
  const say = [o.outcome === 'partial' && items.length ? `${done} of ${items.length} steps` : '', ['blocked', 'paused'].includes(o.outcome) ? o.blocker || o.text : '', t.tools ? `${t.tools} ${t.tools === 1 ? 'step' : 'steps'}` : '', o.ms >= 1000 ? fmtSpan(o.ms) : ''].filter(Boolean);
  return html`<div class="outcome o-${o.outcome}" data-key="${o.key}"><sol-icon name="${icon}"></sol-icon><span><strong>${word}</strong>${say.map((x) => html`<span class="outcome-x">${x}</span>`)}</span>
    ${last && !state.libChat && (o.outcome === 'paused' && state.tl.state === 'paused' && !(state.tl.plan?.items?.length || state.tl.plan?.batch)) ? html`<button type="button" class="mini mini-go" data-resume>Continue</button>`
      : last && !state.libChat && ['partial', 'canceled'].includes(o.outcome) && !state.tl.running ? html`<button type="button" class="mini" data-retry="Continue with what is left.">Continue</button>` : ''}</div>`;
}

const num = (n) => (n || 0).toLocaleString();
function detailsHTML(t) {
  return html`<div class="det-body">
    ${t.usage ? html`<p class="why">${usageLine(t.usage)}</p>` : ''}
    ${t.calls.map((c) => {
      const u = c.usage;
      const rate = u.millis && u.output ? Math.round(u.output / (u.millis / 1000)) : 0;
      return html`<p class="det-call"><code>${u.model}</code> ${u.role === 'compaction' ? 'summary' : ''}
        ${num(u.input)} in${u.cached != null ? html` (${num(u.cached)} cached)` : ''}, ${num(u.output)} out
        ${u.millis ? html`, ${(u.millis / 1000).toFixed(1)} s` : ''}${rate ? html`, ${rate} tok/s` : ''}${u.first_millis ? html`, first token ${(u.first_millis / 1000).toFixed(1)} s` : ''}
        ${u.cost_usd != null ? html`, $${u.cost_usd.toFixed(5)}` : ''}</p>`;
    })}</div>`;
}

// ---------- notices and offers ----------

function eventHTML(p) {
  const n = p.notice, icon = { process: 'device', schedule: 'clock', hook: 'bell' }[n.kind] || 'info';
  return html`<div class="event" data-key="${p.key}"><sol-icon name="${icon}"></sol-icon><div class="event-b"><p><strong>${n.title}</strong> <time class="why">${clock(p.time)}</time></p>${n.text ? html`<p class="why">${n.text}</p>` : ''}</div>
    ${n.kind === 'process' && n.source ? html`<button type="button" class="linkish" data-proc="${n.source}">Output</button>` : n.kind === 'schedule' ? html`<button type="button" class="linkish" data-open-schedules>Schedules</button>` : ''}</div>`;
}

const OFFER_ICON = { task: 'check', event: 'calendar', reminder: 'bell', schedule: 'clock', skill: 'bolt', memory: 'star' };
const answering = new Set();
function offersHTML(p) {
  const shown = p.items.filter((i) => ['open', 'accepted'].includes(i.offer.state));
  if (!shown.length) return '';
  return html`<div class="offers" data-key="${p.key}">${shown.map(({ offer: o, key }) => html`<div class="offer is-${o.state}" data-key="${key}"><sol-icon name="${o.state === 'accepted' ? 'check' : OFFER_ICON[o.kind] || 'info'}"></sol-icon><span class="offer-t">${o.text}</span>
    ${o.state === 'open' && !state.libChat ? html`<button type="button" class="mini mini-go" data-offer="${o.id}" data-accept="1">Yes</button><button type="button" class="mini mini-quiet" data-offer="${o.id}" data-accept="0" aria-label="No: ${o.text}">No</button>` : o.state === 'accepted' ? html`<span class="why">Done</span>` : ''}</div>`)}</div>`;
}

async function answer(session, id, accept, btn) {
  if (answering.has(id)) return;
  answering.add(id);
  for (const b of btn.parentElement.querySelectorAll('button')) b.disabled = true;
  try {
    const o = await answerOffer(session, id, accept);
    const it = state.tl.items.find((i) => i.kind === 'offer' && i.offer.id === id);
    if (it && state.cur === session) { it.offer = { ...it.offer, ...o }; it.rev++; }
  } catch (e) {
    if (e.missing) await sendFollowUp(session, accept ? 'Yes, please do that.' : 'No, thanks.').catch(fail); else fail(e);
  } finally { answering.delete(id); renderTimeline(false); }
}

// ---------- approvals ----------

const ANSWER_COPY = { once: 'Allow once', task: 'For this chat', always: 'Always', deny: 'Deny' };
const ASK = { shell: 'Run this command?', web: 'Open this?' };
function confirmHTML(it) {
  const c = it.confirm, d = describe({ call: c.call, status: 'ok' });
  if (it.status === 'answered') {
    return html`<p class="quiet" data-key="${it.key}"><sol-icon name="${it.answer === 'deny' ? 'lock' : 'check'}"></sol-icon><span>${answerLabel(it.answer)}: <code>${callSummary(c.call, 80) || c.call.tool}</code></span></p>`;
  }
  const busy = state.busy.has(c.id), files = d.files || [], covers = !c.once_only && c.match;
  const does = ['sol_call', 'sol_do', 'mcp'].includes(c.call.tool) && d.title.split(' · ')[0];
  const q = d.type === 'diff' ? `Change ${d.title || 'this file'}?` : ASK[d.type] || `Allow ${does || c.call.tool.replace(/_/g, ' ')}?`;
  return html`<section class="gate" data-key="${it.key}" aria-label="Raygent is waiting for you">
    <p class="gate-q">${q}</p>
    ${c.later ? html`<p class="why">Skipped while you were away. Allowing it does it now.</p>` : ''}
    ${files.some((f) => f.rows.length) ? files.map((f) => raw(diffHTML(f.rows, 60))) : d.command ? html`<pre class="gate-call">${d.command}</pre>` : factsHTML(c.call, does ? 'action' : '')}
    ${c.reason ? html`<p class="why">${c.reason[0].toUpperCase() + c.reason.slice(1)}</p>` : ''}
    <div class="answers">${(c.once_only ? ['once', 'deny'] : ['once', 'task', 'always', 'deny']).map((a) => html`
      <button type="button" class="ans ans-${a}" data-confirm="${c.id}" data-answer="${a}" ${busy ? raw('disabled') : ''}>${ANSWER_COPY[a]}</button>`)}</div>
    ${c.location ? html`<p class="gate-covers">Runs in ${LOCATION[c.location]} on ${c.node}</p>` : ''}
    ${covers ? html`<p class="gate-covers">This chat and Always cover <code>${c.match}</code></p>` : ''}
  </section>`;
}

// While a call or an open pane covers the conversation, the question waiting for the owner, or
// the step in hand, shows over the composer instead.
export function renderAsk() {
  const el = $('ask'), tl = state.tl, covered = !!state.cur && tl.running && getComputedStyle($scroll).display === 'none';
  const ask = covered ? tl.pending() : null, step = covered && !ask ? tl.items.findLast((i) => i.kind === 'tool' && i.status === 'running') : null;
  el.hidden = !ask && !step;
  if (el.hidden) { el.replaceChildren(); return; }
  patch(el, ask ? confirmHTML(ask) : html`<p class="working" role="status"><span class="spin" aria-hidden="true"></span><span class="ask-t">${describe(step).verb} ${describe(step).title}</span><time data-since="${step.since}">${fmtClock(Date.now() - Date.parse(step.since))}</time></p>`);
}
new MutationObserver(renderAsk).observe($('app'), { attributes: true, attributeFilter: ['data-call', 'data-call-view', 'data-canvas', 'data-canvas-size'] });

$timeline.addEventListener('toggle', (e) => {
  const d = e.target;
  if (!(d instanceof HTMLDetailsElement) || !d.dataset.key) return;
  if (d.open === state.open.has(d.dataset.key)) return;
  if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key);
  openRev++;
  renderTimeline(false); // what a card holds is drawn when it opens
}, true);

async function copy(text, btn) {
  try {
    await navigator.clipboard.writeText(text);
    if (btn) { btn.classList.add('done'); setTimeout(() => btn.classList.remove('done'), 1200); }
  } catch { toast('Copy is not available here', { kind: 'error' }); }
}

$timeline.addEventListener('error', (e) => {
  if (e.target.matches?.('img.reply-image')) e.target.replaceWith('Image unavailable · ' + e.target.alt);
}, true);

// WebView does not open target=_blank. Handle Chat and the separate Canvas pane.
document.addEventListener('click', (e) => {
  const a = e.target.closest('.md a, #canvas-links a[data-ext]');
  if (!a || !globalThis.RaygentAndroid?.openLink) return;
  e.preventDefault();
  const url = publicLink(a.href);
  if (url) RaygentAndroid.openLink(url.href);
});

document.addEventListener('click', async (e) => {
  const ex = e.target.closest('[data-example]');
  if (ex) { dictating.discard(); $text.value = ex.dataset.example; autosize(); $text.focus(); return; }
  const co = e.target.closest('[data-copy-out], [data-copy-cmd]');
  if (co) { const it = toolItem(co.dataset.copyOut || co.dataset.copyCmd); if (it) copy(co.dataset.copyCmd ? describe(it).command : plainOutput(it.result?.output ?? it.live), co); return; }
  const lg = e.target.closest('[data-log]');
  if (lg && state.cur) { const it = toolItem(lg.dataset.log); if (it) openLog(state.cur, it.call.id, describe(it).title || it.call.tool); return; }
  const pr = e.target.closest('[data-proc]');
  if (pr && state.cur) { openProcess(state.cur, pr.dataset.proc); return; }
  if (e.target.closest('[data-open-schedules]')) { openSchedules(); return; }
  const go = e.target.closest('[data-go]');
  if (go) { open(go.dataset.go); return; }
  const pj = e.target.closest('[data-go-project]');
  if (pj) { useProject(pj.dataset.goProject, $text.value); return; }
  const of = e.target.closest('[data-offer]');
  if (of && state.cur) { answer(state.cur, of.dataset.offer, of.dataset.accept === '1', of); return; }
  const cc = e.target.closest('[data-copy-code]');
  if (cc) { copy(cc.closest('.codeblock').querySelector('code').textContent, cc); return; }
  const ct = e.target.closest('[data-copy-text]');
  if (ct) { copy(ct.dataset.copyText, ct); return; }
  const rd = e.target.closest('[data-read]');
  if (rd) { readReply(Number(rd.dataset.read)); return; }
  const ed = e.target.closest('[data-edit]');
  if (ed) {
    dictating.discard();
    // Edit sends a new message; the earlier turn stays where it is, so nothing is lost.
    const { files, text } = splitAttachments(ed.dataset.edit);
    state.files = files;
    renderFiles();
    $text.value = text;
    autosize();
    $text.focus();
    $text.setSelectionRange(text.length, text.length);
    toast('Edit it and send. It goes as a new message; the earlier one stays above.');
    return;
  }
  const rt = e.target.closest('[data-retry]');
  if (rt && state.cur) {
    if (state.sending || state.libChat) return;
    state.sending = true;
    try { await sendFollowUp(state.cur, rt.dataset.retry); }
    catch (err) { fail(new Error('Send not confirmed. Check the chat before retrying. ' + err.message)); }
    finally { state.sending = false; }
    return;
  }
  const b = e.target.closest('[data-confirm]');
  if (b && state.cur) {
    const id = b.dataset.confirm;
    state.busy.add(id);
    renderTimeline(false);
    try { await call('raygent.confirm', { session: state.cur, id, answer: b.dataset.answer }); } catch (err) { fail(err); } finally { state.busy.delete(id); renderTimeline(false); }
  }
});

$cancel.addEventListener('click', async () => {
  if (!state.cur) return;
  try { await call('raygent.cancel', { session: state.cur }); } catch (e) { fail(e); }
});
