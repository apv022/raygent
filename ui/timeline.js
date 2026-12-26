// The conversation: prompts, replies, tool cards, approvals.
import { artifactCard } from '/canvas.js';
import { curMode } from '/chat.js';
import { autosize, sendFollowUp } from '/composer.js';
import { bytes, renderFiles } from '/files.js';
import { toast } from '/kit/kit.js';
import {
  agentIcon, agentName, answerLabel, artifactSegments, callSummary, fileSize, fmtMillis, markdown,
  prettyArgs, publicLink, splitAttachments, unspoken, usageLine
} from '/lib.js';
import { readKey, readReply, reader } from '/readaloud.js';
import { call, html, raw, render } from '/sol.js';
import { $, $cancel, $scroll, $text, $timeline, fail, isOpen, state } from '/state.js';
import { dictating } from '/voice.js';
import { handoffHTML } from '/workspace.js';

// ---------- the conversation ----------

const SUGGESTIONS = {
  chat: [
    'Build a wave simulator I can play with',
    'Explain what pairing a device does in Sol',
    'Compare two approaches in a table',
  ],
  coder: [
    'Run the tests and fix whatever fails',
    'Find every TODO in this repo and list them by file',
    'Explain how this project is laid out',
  ],
};
// turns groups the timeline as a conversation: each prompt, then the reply's pieces, with
// runs of tool calls folded into one activity block and the model calls kept for Details.
export function turns(items) {
  const out = [];
  let t = null;
  const newTurn = (user) => { t = { user, parts: [], calls: [], usage: null }; out.push(t); };
  for (const it of items) {
    if (it.kind === 'model') continue;
    if (it.kind === 'user') { newTurn(it); continue; }
    if (!t) newTurn(null);
    if (it.kind === 'call') { t.calls.push(it); continue; }
    if (it.kind === 'usage') { t.usage = it; continue; }
    const last = t.parts[t.parts.length - 1];
    if (it.kind === 'tool' || (it.kind === 'notice' && it.tone === 'warn')) {
      if (last && last.kind === 'activity') last.items.push(it);
      else t.parts.push({ kind: 'activity', items: [it], key: 'act-' + it.key });
      continue;
    }
    t.parts.push(it);
  }
  return out;
}
export function renderTimeline(forceBottom) {
  const near = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 80;
  const tl = state.tl;
  if (!tl.items.length) {
    render($timeline, state.cur
      ? html`<p class="quiet-line">Loading…</p>`
      : state.mode === 'coder'
        ? html`<div class="hello"><h2>What should Coder work on?</h2>
          <p class="why">A separate task with the shell and files above, under your rules. Nothing runs until you send.</p></div>`
        : html`<div class="hello"><img class="hello-face" src="${agentIcon(state.settings)}" alt=""><h2>${agentName(state.settings)}</h2></div>`);
    renderSuggestions();
    return;
  }
  renderSuggestions();
  const ts = turns(tl.items);
  const live = tl.state === 'running' || tl.state === 'confirming';
  render($timeline, html`${ts.map((t, i) => {
    const last = i === ts.length - 1;
    const text = t.parts.filter((p) => p.kind === 'assistant').map((p) => p.text).join('\n\n');
    return html`<section class="turn">
      ${t.user ? userHTML(unspoken(t.user.text).text, unspoken(t.user.text).spoken) : ''}
      <div class="reply">
        ${t.parts.map(partHTML)}
        ${last && live && tl.state === 'running' ? html`<div class="working" aria-label="Working"><span class="working-beam"></span>Working…</div>` : ''}
        ${!(last && live) && (text || t.calls.length) ? html`<div class="msg-actions">
          ${text ? html`<button type="button" class="act" data-copy-text="${text}" aria-label="Copy"><sol-icon name="copy"></sol-icon></button>
            <button type="button" class="act" data-read="${i}" aria-label="${reader.key === readKey(i) ? 'Stop reading' : 'Read aloud'}" aria-pressed="${String(reader.key === readKey(i))}"><sol-icon name="${reader.key === readKey(i) ? 'pause' : 'play'}"></sol-icon></button>` : ''}
          ${t.user ? html`${!state.libChat ? html`<button type="button" class="act" data-retry="${unspoken(t.user.text).text}" aria-label="Retry"><sol-icon name="refresh"></sol-icon></button>` : ''}
            <button type="button" class="act" data-edit="${unspoken(t.user.text).text}" aria-label="Edit and send again"><sol-icon name="edit"></sol-icon></button>` : ''}
          ${t.calls.length ? html`<details class="details" data-key="det-${i}" ${isOpen('det-' + i)}><summary>Details</summary>${detailsHTML(t)}</details>` : ''}
        </div>` : ''}
      </div>
    </section>`;
  })}${!live && curMode() === 'coder' ? handoffHTML() : ''}`);
  if (forceBottom || near) $scroll.scrollTop = $scroll.scrollHeight;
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
  let box = $('suggest');
  if (!state.cur) {
    if (!box) { box = document.createElement('div'); box.id = 'suggest'; box.className = 'suggest'; $('compose').before(box); }
    render(box, html`${SUGGESTIONS[state.mode].map((x) => html`<button type="button" class="suggestion" data-example="${x}">${x}</button>`)}`);
  } else if (box) box.remove();
}
function partHTML(p) {
  switch (p.kind) {
    case 'assistant': return assistantHTML(p.text);
    case 'reasoning': return html`<details class="thought" data-key="${p.key}" ${isOpen(p.key)}><summary>Thought</summary><div class="md">${raw(markdown(p.text))}</div></details>`;
    case 'activity': return activityHTML(p);
    case 'confirm': return confirmHTML(p);
    case 'notice': return html`<p class="notice t-${p.tone || 'plain'}">${p.text}
      ${p.retry ? html`<button data-edit="${p.retry}">Review and resend</button>` : ''}</p>`;
    case 'artifact': return artifactCard(p.ref);
    default: return html``;
  }
}
// assistantHTML shows a reply with the artifact blocks it writes folded away: the saved
// artifact gets its own card, so only a short "Writing …" line shows while one streams.
function assistantHTML(text) {
  const previews = {remaining: 4};
  const segs = artifactSegments(text);
  if (segs.length === 1 && segs[0].kind === 'text') return html`<div class="md">${raw(markdown(text, previews))}</div>`;
  return html`${segs.map((s) => {
    if (s.kind === 'text') return s.text.trim() ? html`<div class="md">${raw(markdown(s.text, previews))}</div>` : '';
    return s.done ? '' : html`<p class="art-writing"><sol-icon name="${s.type === 'html' ? 'grid' : 'file'}"></sol-icon>Writing ${s.title}…</p>`;
  })}`;
}
const VERB = { shell: ['Ran', 'command', 'commands'], read: ['Read', 'file', 'files'], list: ['Listed', 'folder', 'folders'],
  write: ['Wrote', 'file', 'files'], edit: ['Edited', 'file', 'files'], fetch: ['Fetched', 'page', 'pages'],
  sol: ['Ran', 'Sol command', 'Sol commands'], delegate: ['Delegated', 'task', 'tasks'],
  web_search: ['Searched', 'the web', 'the web'], web_read: ['Read', 'page', 'pages'],
  tasks: ['Used', 'Tasks action', 'Tasks actions'], calendar: ['Used', 'Calendar action', 'Calendar actions'],
  skill_search: ['Looked up', 'skill', 'skills'], skill_read: ['Read', 'skill', 'skills'], skill_save: ['Saved', 'skill', 'skills'],
  skill_attempt: ['Attempted to save', 'skill', 'skills'], run: ['Ran', 'script', 'scripts'] };
function activityHTML(p) {
  const tools = p.items.filter((i) => i.kind === 'tool');
  const counts = new Map();
  const action = t => t.call.tool === 'skill_save' && t.status !== 'ok' ? 'skill_attempt' : t.call.tool;
  for (const t of tools) counts.set(action(t), (counts.get(action(t)) || 0) + 1);
  const running = tools.some((t) => t.status === 'running');
  const refused = tools.filter((t) => t.status === 'denied').length;
  const failed = tools.filter((t) => t.status === 'error').length;
  let summary;
  if (tools.length === 1) {
    const t = tools[0];
    summary = html`<span class="act-verb">${(VERB[action(t)] || ['Used'])[0]}</span> <code>${callSummary(t.call, 90)}</code>`;
  } else {
    summary = html`${[...counts].map(([tool, n], i) => {
      const v = VERB[tool] || ['Used', tool, tool];
      return html`${i ? ', ' : ''}${i ? v[0].toLowerCase() : v[0]} ${n} ${n === 1 ? v[1] : v[2]}`;
    })}`;
  }
  const saveFailed = tools.some(t => t.call.tool === 'skill_save' && ['denied','error'].includes(t.status));
  return html`${saveFailed ? html`<p class="notice t-warn">Skill save failed. See the tool result below.</p>` : ''}<details class="activity ${running ? 'is-running' : ''}" data-key="${p.key}" ${isOpen(p.key)}>
    <summary><span class="act-icon" aria-hidden="true"></span><span class="act-sum">${summary}</span>
      ${refused ? html`<span class="tag tag-no">${refused} refused</span>` : ''}${failed ? html`<span class="tag tag-err">${failed} failed</span>` : ''}
      ${running ? html`<span class="tag">running</span>` : ''}</summary>
    <div class="act-body">${p.items.map((it) => it.kind === 'tool' ? toolHTML(it) : html`<p class="notice t-warn">${it.text}</p>`)}</div>
  </details>`;
}
function toolHTML(it) {
  const d = it.decision, r = it.result;
  const denied = it.status === 'denied';
  return html`<details class="tool s-${it.status}" data-key="${it.key}" ${isOpen(it.key)}>
    <summary><span class="tool-name">${it.call.tool}</span><span class="tool-sum">${callSummary(it.call)}</span>
      <span class="tool-end">${denied ? 'refused' : r ? fmtMillis(r.millis) : it.status === 'running' ? '…' : ''}</span></summary>
    ${denied && d?.reason ? html`<p class="refusal">${d.reason}</p>` : ''}
    <div class="tool-body">
      <pre class="args">${prettyArgs(it.call.arguments)}</pre>
      ${r ? html`<pre class="out ${r.is_error ? 'err' : ''}">${r.output || '(no output)'}</pre>
        ${r.truncated ? html`<p class="why">Cut short for the model${r.saved_at ? html`; the full output is in <code>${r.saved_at}</code>` : ''}.</p>` : ''}` : ''}
      ${d?.rules?.length ? html`<p class="why">Rule ${d.rules.join(', ')}${d.reason ? `: ${d.reason}` : ''}</p>` : ''}
    </div></details>`;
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
const ANSWER_COPY = { once: 'Allow once', task: 'Allow for this chat', always: 'Always allow', deny: 'Deny' };
function confirmHTML(it) {
  const c = it.confirm;
  if (it.status === 'answered') {
    return html`<p class="notice t-plain">${answerLabel(it.answer)}: <code>${c.call.tool} ${callSummary(c.call, 80)}</code></p>`;
  }
  const busy = state.busy.has(c.id);
  return html`<section class="gate" aria-label="Raygent is waiting for you">
    <p class="gate-q">Allow Raygent to run this?</p>
    <pre class="gate-call"><span class="tool-name">${c.call.tool}</span> ${c.once_only ? c.call.arguments : callSummary(c.call, 400)}</pre>
    ${c.reason ? html`<p class="why">${c.reason}</p>` : ''}
    <div class="answers">${(c.once_only ? ['once','deny'] : ['once', 'task', 'always', 'deny']).map((a) => html`
      <button type="button" class="ans ans-${a}" data-confirm="${c.id}" data-answer="${a}" ${busy ? raw('disabled') : ''}>${ANSWER_COPY[a]}</button>`)}</div>
  </section>`;
}
$timeline.addEventListener('toggle', (e) => {
  const d = e.target;
  if (!(d instanceof HTMLDetailsElement) || !d.dataset.key) return;
  if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key);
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
