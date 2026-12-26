// Memory and skills.
import { patch } from '/dom.js';
import { toast } from '/kit/kit.js';
import { showPage } from '/pages.js';
import { call, html, raw, render } from '/sol.js';
import { $, fail, state } from '/state.js';

// ---------- memory & skills ----------

const SKILL_GROUPS = [
  { state: 'pending', title: 'Waiting for your review', empty: '' },
  { state: 'active', title: 'Skills', empty: 'None yet. Raygent offers one after work worth repeating.' },
  { state: 'candidate', title: 'Seen once', empty: '' },
  { state: 'archived', title: 'Turned off', empty: '' },
];
export async function loadLearned() {
  try { state.learned = await call('raygent.learned', {}); } catch (e) {
    state.learned = null;
    $('learned-body').textContent = e?.message || 'Memory unavailable. Check the selected runner.';
    return;
  }
  const pending = state.learned.skills.filter((s) => s.state === 'pending').length;
  render($('learned-count'), pending ? html`${pending}` : html``);
  renderLearned();
}

function memoryEditor(m, panel) {
  if (!panel.memory_device || !m.text.startsWith('# ')) return html`<pre class="item-body">${m.text}</pre>`;
  const body = m.text.substring(m.text.indexOf('\n') + 1).trim();
  return html`<form class="editor" data-memory="${m.name}">
    <textarea aria-label="Edit ${m.name}" rows="5">${body}</textarea>
    <p class="why" role="status">Use in new sessions. Keep passwords and keys out of memory.</p>
    <button class="mini mini-go" type="submit">Save on ${panel.memory_name || 'runner'}</button>
  </form>`;
}

$('learned-body').addEventListener('submit', async e => {
  const form = e.target.closest('[data-memory]');
  if (!form) return;
  e.preventDefault();
  const panel = state.learned;
  const fact = panel.memories.find(m => m.name === form.dataset.memory);
  const input = form.querySelector('textarea'), status = form.querySelector('[role=status]');
  const body = input.value.trim();
  if (!fact || !body) { status.textContent = 'Enter the corrected facts.'; return; }
  const button = form.querySelector('button');
  button.disabled = true;
  input.readOnly = true;
  try {
    const response = await fetch('/api/memory-correction', {
      method: 'POST', headers: {'Content-Type':'application/json', 'X-Raygent-Settings':'memory'},
      body: JSON.stringify({ device: panel.memory_device, name: fact.name, before: fact.text,
        after: fact.text.split('\n')[0] + '\n\n' + body }),
    });
    if (!response.ok) throw new Error(await response.text());
    toast('Memory corrected for new sessions.');
    await loadLearned();
  } catch (err) {
    status.textContent = err?.message || 'Save unconfirmed. Keep your edit and check the runner.';
  } finally { button.disabled = false; input.readOnly = false; }
});

let find = '';
function renderLearned() {
  const L0 = state.learned;
  if (!L0) return;
  const q = find.trim().toLowerCase(), hit = (...t) => !q || t.join(' ').toLowerCase().includes(q);
  const L = { ...L0, skills: L0.skills.filter((s) => hit(s.name, s.description, s.body)), memories: L0.memories.filter((m) => hit(m.name, m.text)) };
  const many = L0.skills.length + L0.memories.length > 6;
  const box = many ? html`<label class="side-search page-search"><sol-icon name="search"></sol-icon><input type="search" data-find placeholder="Search memory and skills" aria-label="Search memory and skills" value="${find}"></label>` : '';
  if (L.shared || state.status?.remote || state.settings?.host) {
    patch($('learned-body'), html`${box}
      <p class="why">Shared memory and active skills on ${L.memory_name || state.settings?.host_name || state.status?.node || 'the runner'}.</p>
      <section class="group"><h3>Memory</h3>
        ${L.memories.map(m => html`<details class="item"><summary>${m.name}</summary>${memoryEditor(m, L)}</details>`)}
      </section>
      <section class="group"><h3>Skills</h3>
        ${L.skills.map(s => html`<p class="why"><strong>${s.name}</strong> · ${s.description}</p>`)}
      </section>
      ${!L.memories.length && !L.skills.length ? html`<p class="why">No entries available. Check the runner connection and version.</p>` : ''}`);
    return;
  }
  const skill = (s) => {
    const k = 'sk-' + s.name, acts = {
      pending: [['approve', 'Approve'], ['reject', 'Reject']],
      candidate: [['approve', 'Make it a skill'], ['reject', 'Dismiss']],
      active: [[s.pinned ? 'unpin' : 'pin', s.pinned ? 'Unpin' : 'Pin'], ['archive', 'Turn off']],
      archived: [['restore', 'Turn on'], ...(L.can_delete_skills ? [['delete', 'Delete']] : [])],
    }[s.state];
    return html`<details class="item" data-key="${k}" ${state.open.has(k) ? raw('open') : ''}>
    <summary><span class="item-name">${s.name}</span><span class="item-desc">${s.description || ''}</span>
      <span class="item-meta">${[s.pinned && 'pinned', s.uses && `${s.uses} use${s.uses === 1 ? '' : 's'}`].filter(Boolean).join(' · ')}</span></summary>
    ${edit?.skill === s.name ? html`<form class="editor" data-skill-edit="${s.name}" data-revision="${s.revision || ''}">
        <textarea class="code" rows="12" name="text" aria-label="Text of ${s.name}" spellcheck="false">${s.body}</textarea>
        <p class="t-err" role="alert"></p><div class="row-actions"><button class="mini mini-go" type="submit">Save</button><button class="mini" type="button" data-edit-off>Cancel</button></div></form>`
      : html`<pre class="item-body">${s.body}</pre>
    <div class="item-actions">${acts.map(([a, label]) => html`<button type="button" class="mini ${a === 'approve' ? 'mini-go' : ''}" data-skill="${s.name}" data-revision="${s.revision || ''}" data-act="${a}">${label}</button>`)}
      ${s.revision && s.state !== 'candidate' ? html`<button type="button" class="mini" data-edit-skill="${s.name}">Edit</button>` : ''}
      ${s.learned_in && state.sessions.some((x) => x.id === s.learned_in) ? html`<button type="button" class="linkish" data-go="${s.learned_in}">From this chat</button>` : ''}</div>`}
  </details>`;
  };
  patch($('learned-body'), html`<div class="page-tools" data-key="tools">${box}<span class="grow"></span><button type="button" class="mini" data-fact-new>Add a fact</button></div>
    ${edit?.add ? html`<form class="editor fact-form" data-fact-add data-key="add">
        <textarea name="text" rows="2" maxlength="400" required aria-label="Fact" placeholder="Prefers metric units"></textarea>
        <div class="row-actions"><select class="select" name="kind" aria-label="About">${KINDS.map(([v, t]) => html`<option value="${v}">${t}</option>`)}</select>
          <input name="subject" class="fact-subject" aria-label="Project name" placeholder="Project name" hidden>
          <button class="mini mini-go" type="submit">Remember</button><button class="mini" type="button" data-edit-off>Cancel</button></div>
        <p class="t-err" role="alert"></p></form>` : ''}
    ${skills('pending', skill)}
    <section class="group" data-key="memory"><h3>Memory</h3>
      ${L.memories.map((m) => m.facts?.length ? html`<div class="facts-of" data-key="mem-${m.name}"><p class="pop-label">${m.name.replace(/-/g, ' ')}</p><ul class="fact-list">${m.facts.map(factHTML)}</ul></div>`
        : html`<details class="item" data-key="mem-${m.name}" ${state.open.has('mem-' + m.name) ? raw('open') : ''}>
        <summary><span class="item-name">${m.name}</span><span class="item-desc">${m.text.replace(/^#.*\n+/, '').split('\n')[0]}</span></summary>
        ${memoryEditor(m, L)}
        <div class="item-actions"><button type="button" class="mini mini-no" data-forget="${m.name}">Forget</button></div>
      </details>`)}
      ${gone ? html`<p class="fact-gone" role="status" data-key="gone">Forgot “${gone.text}” <button type="button" class="linkish" data-fact-undo>Undo</button></p>` : ''}
      ${!L.memories.length && !gone ? html`<p class="why">${q ? 'Nothing matches.' : 'Nothing yet. Say “remember that…” in a chat, or add a fact here.'}</p>` : ''}
    </section>
    ${skills('active', skill)}${skills('candidate', skill)}${skills('archived', skill)}`);

  function skills(which, one) {
    const g = SKILL_GROUPS.find((x) => x.state === which), list = L.skills.filter((s) => s.state === which);
    if (!list.length && (!g.empty || q)) return '';
    return html`<section class="group" data-key="g-${which}"><h3>${g.title}</h3>${list.length ? list.map(one) : html`<p class="why">${g.empty}</p>`}</section>`;
  }
}

// ---------- facts ----------

const KINDS = [['preference', 'My preferences'], ['identity', 'Me'], ['person', 'Someone I know'], ['project', 'A project'], ['decision', 'A decision'], ['commitment', 'Something to do'], ['work', 'Work done']];
let edit = null; // { fact: key } | { skill: name } | { add: true }
let gone = null; // the fact last forgotten, until the page is left
const keyOf = (f) => f.subject + '\n' + f.text;

function factHTML(f) {
  const k = keyOf(f), day = f.date ? new Date(f.date + 'T12:00').toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) : '';
  const from = f.source && state.sessions.some((s) => s.id === f.source);
  if (edit?.fact === k) {
    return html`<li class="fact" data-key="${k}"><form class="editor" data-fact-edit="${k}"><textarea name="text" rows="2" maxlength="400" aria-label="Fact">${f.text}</textarea>
      <p class="t-err" role="alert"></p><div class="row-actions"><button class="mini mini-go" type="submit">Save</button><button class="mini" type="button" data-edit-off>Cancel</button></div></form></li>`;
  }
  return html`<li class="fact ${f.closed ? 'is-closed' : ''}" data-key="${k}">
    ${f.kind === 'commitment' ? html`<input type="checkbox" data-fact-done="${k}" aria-label="Done: ${f.text}" ${f.closed ? raw('checked disabled') : ''}>` : ''}
    <span class="fact-t">${f.text} <span class="fact-m">${[f.basis === 'inferred' && 'Guessed', day].filter(Boolean).join(' · ')}${from ? html`${day || f.basis === 'inferred' ? ' · ' : ''}<button type="button" class="linkish" data-go="${f.source}">chat</button>` : ''}</span></span>
    <button type="button" class="act" data-fact-open="${k}" aria-label="Edit: ${f.text}" title="Edit"><sol-icon name="edit"></sol-icon></button>
    <button type="button" class="act" data-fact-forget="${k}" aria-label="Forget: ${f.text}" title="Forget"><sol-icon name="trash"></sol-icon></button></li>`;
}

const factOf = (k) => (state.learned?.memories || []).flatMap((m) => m.facts || []).find((f) => keyOf(f) === k);
async function changeFact(q) {
  const { receipt } = await call('raygent.fact', q);
  await loadLearned();
  return receipt;
}
document.addEventListener('leavepage', (e) => { if (e.detail === 'learned') { edit = null; gone = null; } });

$('learned-body').addEventListener('change', async (e) => {
  if (e.target.name === 'kind') { const i = e.target.form.elements.subject; i.hidden = e.target.value !== 'project'; i.required = !i.hidden; return; }
  const k = e.target.dataset?.factDone;
  if (!k) return;
  e.target.disabled = true;
  try { await changeFact({ op: 'done', old: factOf(k).text }); } catch (err) { e.target.disabled = false; e.target.checked = false; fail(err); }
});
$('learned-body').addEventListener('submit', async (e) => {
  const f = e.target, add = f.matches('[data-fact-add]'), sk = f.dataset.skillEdit, was = f.dataset.factEdit && factOf(f.dataset.factEdit);
  if (!add && !sk && !was) return;
  e.preventDefault();
  const text = f.elements.text.value.trim(), alert = f.querySelector('[role=alert]'), b = f.querySelector('[type=submit]');
  if (!text) return;
  b.disabled = true;
  alert.textContent = '';
  try {
    if (sk) state.learned = await call('raygent.skill_edit', { name: sk, revision: f.dataset.revision, text });
    else if (was) await call('raygent.fact', { op: 'correct', subject: was.subject, kind: was.kind, old: was.text, text, ...(was.due ? { due: was.due } : {}) });
    else await call('raygent.fact', { op: 'remember', kind: f.elements.kind.value, subject: f.elements.kind.value === 'project' ? f.elements.subject.value.trim() : '', text });
    edit = null;
    await loadLearned();
  } catch (err) { alert.textContent = err.message; b.disabled = false; }
});
$('learned-body').addEventListener('click', async (e) => {
  const t = (q) => e.target.closest(q);
  if (t('[data-edit-off]')) { edit = null; renderLearned(); return; }
  if (t('[data-fact-new]')) { edit = { add: true }; renderLearned(); $('learned-body').querySelector('[data-fact-add] textarea').focus(); return; }
  const es = t('[data-edit-skill]');
  if (es) { edit = { skill: es.dataset.editSkill }; renderLearned(); return; }
  const eo = t('[data-fact-open]');
  if (eo) { edit = { fact: eo.dataset.factOpen }; renderLearned(); $('learned-body').querySelector('[data-fact-edit] textarea').focus(); return; }
  const ff = t('[data-fact-forget]');
  if (ff) {
    const f = factOf(ff.dataset.factForget);
    ff.disabled = true;
    try { gone = f; await changeFact({ op: 'forget', subject: f.subject, old: f.text }); } catch (err) { gone = null; ff.disabled = false; fail(err); }
    return;
  }
  if (t('[data-fact-undo]') && gone) {
    const f = gone;
    try { gone = null; await changeFact({ op: 'remember', subject: f.subject, kind: f.kind, text: f.text, ...(f.due ? { due: f.due } : {}) }); } catch (err) { gone = f; renderLearned(); fail(err); }
  }
});

$('learned-btn').addEventListener('click', async () => { showPage('learned'); await loadLearned(); });
$('learned-body').addEventListener('input', (e) => {
  if (!e.target.matches('[data-find]')) return;
  find = e.target.value;
  renderLearned();
});
$('learned-body').addEventListener('toggle', (e) => {
  const d = e.target;
  if (d instanceof HTMLDetailsElement && d.dataset.key) { if (d.open) state.open.add(d.dataset.key); else state.open.delete(d.dataset.key); }
}, true);

$('learned-body').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-skill],[data-forget]');
  if (!b) return;
  if (b.dataset.act === 'delete' && !confirm(`Delete the skill “${b.dataset.skill}” for good?`)) return;
  if (b.dataset.forget && !confirm(`Forget “${b.dataset.forget}”?`)) return;
  try {
    state.learned = b.dataset.forget
      ? await call('raygent.forget', { name: b.dataset.forget })
      : await call('raygent.skill', { name: b.dataset.skill, action: b.dataset.act, revision: b.dataset.revision });
    renderLearned();
    loadLearned();
  } catch (err) { fail(err); }
});

export async function makeSkill() {
  if (!state.cur) return;
  const session = state.cur;
  if (!confirm('Match the last successful Workbox conversion to one double-quoted input (trim, spacing or case), then test the steps on synthetic text in the offline Workbox? Requires Workbox and Skills. The draft stays pending for review.')) return;
  toast('Checking the recipe in the Workbox…');
  try {
    const out = await call('raygent.draft_skill', { session });
    if (session !== state.cur) return;
    state.open.add('sk-' + out.skill);
    await loadLearned();
    showPage('learned');
    $('learned-body').querySelector('[data-key="sk-' + CSS.escape(out.skill) + '"]')?.scrollIntoView({ block: 'nearest' });
  } catch (err) { fail(err); }
}
