// Memory and skills.
import { toast } from '/kit/kit.js';
import { showPage } from '/pages.js';
import { call, html, raw, render } from '/sol.js';
import { $, fail, state } from '/state.js';

// ---------- memory & skills ----------

const SKILL_GROUPS = [
  { state: 'pending', title: 'Waiting for your review', empty: '' },
  { state: 'active', title: 'Skills', empty: 'No skills yet. Raygent drafts one when it does the same kind of work twice, or use “Make a skill” on a finished task.' },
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
    render($('learned-body'), html`${box}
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
  const skill = (s) => html`<details class="item" data-key="sk-${s.name}" ${state.open.has('sk-' + s.name) ? raw('open') : ''}>
    <summary><span class="item-name">${s.name}</span><span class="item-desc">${s.description || ''}</span>
      <span class="item-meta">${s.pinned ? 'pinned' : ''}${s.uses ? html` ${s.uses} use${s.uses === 1 ? '' : 's'}` : ''}</span></summary>
    <pre class="item-body">${s.body}</pre>
    <div class="item-actions">${{
      pending: [['approve', 'Approve'], ['reject', 'Reject']],
      candidate: [['approve', 'Make it a skill'], ['reject', 'Dismiss']],
      active: [[s.pinned ? 'unpin' : 'pin', s.pinned ? 'Unpin' : 'Pin'], ['archive', 'Turn off']],
      archived: [['restore', 'Turn on'], ...(L.can_delete_skills ? [['delete', 'Delete']] : [])],
    }[s.state].map(([a, label]) => html`<button type="button" class="mini ${a === 'approve' ? 'mini-go' : ''}" data-skill="${s.name}" data-revision="${s.revision || ''}" data-act="${a}">${label}</button>`)}</div>
  </details>`;
  render($('learned-body'), html`${box}
    <p class="why">Raygent learns after a finished task. A skill is a recipe it can follow again; it never gives permission for anything.</p>
    ${SKILL_GROUPS.map((g) => {
      const list = L.skills.filter((s) => s.state === g.state);
      if (!list.length && !g.empty) return '';
      return html`<section class="group"><h3>${g.title}</h3>${list.length ? list.map(skill) : html`<p class="why">${g.empty}</p>`}</section>`;
    })}
    <section class="group"><h3>Memory</h3>
      ${L.memories.length ? L.memories.map((m) => html`<details class="item" data-key="mem-${m.name}" ${state.open.has('mem-' + m.name) ? raw('open') : ''}>
        <summary><span class="item-name">${m.name}</span><span class="item-desc">${m.text.replace(/^#.*\n+/, '').split('\n')[0]}</span></summary>
        ${memoryEditor(m, L)}
        <div class="item-actions"><button type="button" class="mini mini-no" data-forget="${m.name}">Forget</button></div>
      </details>`) : html`<p class="why">Nothing remembered yet. Facts about you and your projects show up here as Raygent learns them.</p>`}
    </section>`);
}

$('learned-btn').addEventListener('click', async () => { showPage('learned'); await loadLearned(); });
$('learned-body').addEventListener('input', (e) => {
  if (!e.target.matches('[data-find]')) return;
  find = e.target.value;
  renderLearned();
  const i = $('learned-body').querySelector('[data-find]');
  if (i) { i.focus(); i.setSelectionRange(find.length, find.length); }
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
