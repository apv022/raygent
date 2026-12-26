// Chat access: which runner Chat uses, what its Workbox mounts at /work, and the owner's access
// level (docs/CHAT-ACCESS.md). The level is stored and enforced on the runner; this module only
// shows it and asks the runner to change it. A runner that can't be reached is shown as such,
// never replaced by this device.

import { toast } from '/kit/kit.js';

const LEVELS = [
  { mode: 'ask', label: 'Ask Every Time', short: 'Ask every time', why: 'Approve every tool call, including reads.' },
  { mode: 'changes', label: 'Ask Before Changes', short: 'Ask before changes', why: 'Known reads run automatically. Changes, installs and unrecognized commands need approval.' },
  { mode: 'full', label: 'Full Access', short: 'Full access', why: 'Chat can read, change and delete files and install packages in the Workbox without asking.' },
];
const SHORT = { off: 'Files off', ...Object.fromEntries(LEVELS.map(l => [l.mode, l.short])) };

const el = (tag, props = {}, ...kids) => {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k === 'class') e.className = v;
    else if (k === 'text') e.textContent = v;
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (v !== undefined && v !== null && v !== false) e.setAttribute(k, v === true ? '' : v);
  }
  e.append(...kids.filter(k => k !== null && k !== undefined));
  return e;
};

const state = { access: null, error: '', busy: false };
let chip, dialog, body, sequence = 0, task = '';

let draft;
export function projectDraft(project, node) {
  draft = { project, node };
  if (chip) {
    ++sequence;
    state.busy = false;
    chip.hidden = false;
    refreshAccess();
  }
}

async function request(init) {
  if (!task && draft && document.getElementById('app').dataset.mode === 'coder') {
    const {project, node} = draft;
    if (init.body) project.access = JSON.parse(init.body).mode;
    return {project:'new', draft:true, node, root:project.path, mode:project.access || 'full', label:SHORT[project.access || 'full'], revision:'new', available:true};
  }
  const res = await fetch('/api/chat-access' + (task ? '?project=' + encodeURIComponent(task) : ''), { cache: 'no-store', redirect: 'error', ...init });
  const text = await res.text();
  if (!res.ok) throw new Error(text.trim() || res.statusText);
  const result = JSON.parse(text);
  if ((result.project || '') !== task) throw new Error('Check the task and update the selected runner.');
  return result;
}

export async function refreshAccess() {
  if (state.busy || chip?.hidden) return;
  const seq = ++sequence;
  if (dialog?.open) render([note('Checking the runner…', 'status')]);
  try {
    const access = await request({});
    if (seq !== sequence) return;
    state.access = access;
    state.error = '';
  } catch (e) {
    if (seq !== sequence) return;
    state.access = null;
    state.error = e.message;
  }
  paint();
}

async function setLevel(shown, mode) {
  if (state.busy || state.access !== shown || !dialog.open) return;
  const seq = ++sequence;
  const revision = shown.revision;
  state.busy = true;
  render([note('Saving on ' + state.access.node + '…', 'status')]);
  try {
    const access = await request({ method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify({ mode, revision }) });
    if (seq !== sequence) return refreshAccess();
    state.access = access;
    state.error = '';
  } catch (e) {
    if (seq !== sequence) return;
    state.access = null;
    state.error = e.message;
  }
  state.busy = false;
  if (state.access) dialog.close();
  else if (!dialog.open) toast(state.error, { kind: 'error' });
  paint();
}

function paint() {
  if (!chip) return;
  const a = state.access;
  chip.classList.toggle('access-warn', a ? !a.available : !!state.error);
  chip.lastChild.textContent = a ? (a.available ? SHORT[a.mode] || a.label : 'Files unavailable') : state.error ? 'Access unavailable' : 'Access';
  const name = task || a?.draft ? 'Coder' : 'Chat';
  chip.title = a ? `${name} access on ${a.node}: ${a.label}. /work is ${a.root || 'not set'}.` : name + ' access: ' + (state.error || 'the selected runner can’t be reached');
  chip.setAttribute('aria-label', chip.title);
  if (!dialog.open) return;
  if (!a) {
    render([note(state.error || 'The selected runner can’t be reached.', 'alert'),
      note('Check Run tasks on in Settings. Nothing runs on this device instead.'),
      action('access-retry', 'Check again', refreshAccess)]);
    return;
  }
  choices(a);
}

function note(text, role) {
  return el('p', { class: role === 'alert' ? 'notice t-err' : 'why', role, text });
}

function action(id, text, onclick, style = '') {
  return el('button', { type: 'button', class: 'mini ' + style, id, text, onclick });
}

// Keep the native modal (focus containment, Escape, Android Back and swipe dismissal).
// On wider screens align it above the trigger, falling back to the centred dialog.
function position() {
  if (!dialog.open) return;
  const d = dialog.querySelector('dialog');
  const r = chip.getBoundingClientRect();
  const above = r.top - d.offsetHeight - 8;
  const anchored = innerWidth > 760 && above >= 12 && r.top <= innerHeight;
  d.classList.toggle('access-anchored', anchored);
  if (anchored) {
    d.style.left = Math.max(12, Math.min(r.left, innerWidth - d.offsetWidth - 12)) + 'px';
    d.style.top = above + 'px';
  } else {
    d.style.removeProperty('left');
    d.style.removeProperty('top');
  }
}

function render(children, focus) {
  body.replaceChildren(...children.filter(Boolean));
  position();
  dialog.querySelector('dialog').scrollTop = 0;
  if (focus) focus.focus();
  else body.focus({ preventScroll: true });
}

function context(a) {
  return el('p', { class: 'access-context' }, el('span', { id: 'access-node', text: a.node }),
    a.project ? ' · This Coder task' : a.root_kind === 'soldrive' ? ' · SolDrive' : ' · Local folder');
}

function choices(a, restore) {
  const group = el('div', { class: 'access-levels', role: 'group', 'aria-label': a.project ? 'Project access level' : 'Chat access level' });
  const unavailable = !a.available || !a.revision || !a.root;
  let focus;
  for (const level of LEVELS) {
    const selected = a.mode === level.mode;
    const button = el('button', {
      type: 'button', class: 'access-level', 'aria-pressed': String(selected),
      'data-access': level.mode, disabled: unavailable,
      onclick: () => selected && !a.default ? dialog.close() : review(a, level),
    }, el('span', { text: level.label }), el('span', { class: 'access-mark', 'aria-hidden': 'true' }));
    group.append(button);
    if (level.mode === (restore || a.mode)) focus = button;
  }
  const detailsButton = action('access-details', 'Details', () => details(a));
  const status = a.mode === 'off' ? (a.project ? 'Shell off' : 'Files off') + ' · Choose a level to continue.' : a.default && a.root_kind === 'soldrive' ? 'Reading your SolDrive asks until you choose a level.' : 'Sharing still needs approval.';
  render([el('div', { class: 'access-summary' }, context(a), detailsButton),
    unavailable ? note('Workbox unavailable. ' + (a.reason || 'Check the runner.'), 'alert') : null,
    a.project ? scope(a) : null, group, note(unavailable ? a.label : status)], restore === 'details' || unavailable ? detailsButton : focus || group.firstChild);
}

const provider = 'Applies to all chats on this runner. File contents used by Chat can reach your model provider.';
const sharing = 'Public web searches and page reads run unless set to Ask Every Time or restricted by rules. Publishing and sharing still need approval.';
const pending = 'Switching cancels pending approvals.';
const always = (a) => a.always?.length ? el('div', { class: 'access-always' }, el('strong', { text: 'Always allowed' }), el('ul', {}, ...a.always.map(t => el('li', {}, el('code', { text: t })))), note('Revoking access clears these.')) : null;
const jobs = pending + ' Reducing or revoking access asks the runner to stop running Workbox jobs. Completed changes remain.';

function scope(a) {
  return el('p', { class: 'access-scope' }, a.mode === 'off' ? 'Proposed folder for /work' : 'Folder mounted at /work', el('code', { id: 'access-root', text: a.root || '—' }));
}

function review(a, level) {
  const full = level.mode === 'full';
  const confirm = action(full ? 'access-full-yes' : 'access-apply',
    full ? 'Turn on Full Access' : a.mode === 'off' ? 'Grant access' : 'Apply change',
    () => setLevel(a, level.mode), full ? 'mini-danger' : 'mini-go');
  render([context(a), el('strong', { text: level.label }), scope(a),
    note(a.project && full ? 'Run project commands and edit files without routine approval.' : a.project && level.mode === 'ask' ? 'Approve every project shell call, including reads.' : level.why),
    a.project ? note('Only this task, including scheduled turns. Shell output can reach the model provider. Rules and sharing approvals still apply.') : note(provider),
    a.project ? null : note(sharing),
    !a.project && full ? note('Protected files and rules stay restricted. Use Coder for unfamiliar code.') : null,
    note(a.draft ? 'Applies from the first prompt on this project.' : a.project ? 'Switching cancels the current turn. Reducing access stops the project container. Completed changes remain.' : a.mode === 'off' ? pending : jobs),
    el('div', { class: 'row-actions' },
      action('access-cancel', 'Cancel', () => choices(a, level.mode)), confirm)]);
}

function details(a) {
  const protectedPaths = a.read_only || [];
  const facts = el('dl', { class: 'access-facts' },
    el('dt', { text: 'Read-only' }), el('dd', { text: (protectedPaths.join(', ') || 'None') +
      (protectedPaths.includes('Raygent') ? ' (Raygent/Workspace stays writable)' : '') }),
    el('dt', { text: 'Hidden' }), el('dd', { text: (a.hidden || []).join(', ') || 'None' }),
    el('dt', { text: 'Container' }), el('dd', { text: (a.container || '—') + (a.network ? ' · networking on' : ' · offline') }));
  const actions = el('div', { class: 'row-actions' }, action('access-back', 'Back', () => choices(a, 'details')));
  // The runner can persist 'off' before confirming that existing jobs stopped.
  const retry = a.mode === 'off' && !a.default && a.revision;
  if (!a.draft && a.revision && (a.mode !== 'off' || retry)) {
    actions.append(action('access-revoke', retry ? 'Retry revocation' : a.project ? 'Revoke shell access' : 'Revoke file access',
      () => setLevel(a, 'off'), 'mini-danger'));
  }
  if (a.project) {
    render([context(a), scope(a), note(a.label), note(a.draft ? 'Applies when you send the first prompt.' : a.network ? 'Internet enabled' : 'Offline'),
      note('This task uses its own project container. Ask Before Changes checks known reads. It does not make the mount read-only. Rules can still deny or ask. Revoking shell access stops this task’s container.'), always(a), actions]);
    return;
  }
  render([context(a), el('strong', { text: a.label + (a.default && a.mode !== 'off' ? ' (default)' : '') }), scope(a), facts, note(provider), note(sharing),
    note('Files persist on the runner. Packages and home survive restarts but reset when the container is replaced. Reads use a separate offline view.'),
    note('Approval covers everything a command starts. Use Coder for unfamiliar code and installers.'),
    note(jobs), retry ? note('If a job stop was unconfirmed, retry revocation to stop it again.') : null, always(a), actions]);
}

function open() {
  dialog.show();
  chip.setAttribute('aria-expanded', 'true');
  if (!state.busy) refreshAccess();
}

function init() {
  const runner = document.getElementById('runner-chip');
  chip = el('button', { id: 'access-chip', class: 'ctx', type: 'button', 'aria-haspopup': 'dialog' }, el('sol-icon', { name: 'lock' }), el('span', { class: 'ctx-t', text: 'Access' }));
  document.getElementById('context').append(chip);
  dialog = el('sol-dialog', { id: 'access-dialog', heading: 'Chat access' });
  body = el('div', { id: 'access-body', class: 'access-body', tabindex: '-1' });
  dialog.append(body);
  document.body.append(dialog);
  chip.addEventListener('click', open);
  chip.setAttribute('aria-controls', dialog.id);
  chip.setAttribute('aria-expanded', 'false');
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    chip.setAttribute('aria-expanded', 'false');
    if (!chip.hidden) chip.focus({ preventScroll: true });
  });
  new ResizeObserver(position).observe(dialog.querySelector('dialog'));
  window.addEventListener('resize', position);
  const app = document.getElementById('app');
  const showFor = () => {
    const coder = app.dataset.mode === 'coder';
    const next = coder ? app.dataset.accessTask || '' : '';
    if (!coder || next) draft = null;
    chip.hidden = coder && !next && !draft;
    task = next;
    ++sequence;
    state.busy = false;
    state.access = null;
    if (dialog.open) dialog.close();
    dialog.setAttribute('heading', coder ? 'Coder access' : 'Chat access');
    paint();
    refreshAccess();
  };
  new MutationObserver(showFor).observe(app, { attributes: true, attributeFilter: ['data-mode','data-access-task'] });
  // A different runner means a different Workbox and level.
  let lastRunner = runner.textContent;
  new MutationObserver(() => {
    if (runner.textContent === lastRunner) return;
    lastRunner = runner.textContent;
    state.busy = false;
    state.access = null;
    paint();
    refreshAccess();
  }).observe(runner, { childList: true, characterData: true, subtree: true });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshAccess(); });
  showFor();
  refreshAccess();
}

if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
else init();
