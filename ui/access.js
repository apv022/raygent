// Chat access: which runner Chat uses, what its Workbox mounts at /work, and the owner's access
// level (docs/CHAT-ACCESS.md). The level is stored and enforced on the runner; this module only
// shows it and asks the runner to change it. A runner that can't be reached is shown as such,
// never replaced by this device.

const LEVELS = [
  { mode: 'ask', label: 'Ask Every Time', short: 'Ask every time', why: 'Every tool call waits for you, reads included.' },
  { mode: 'changes', label: 'Ask Before Changes', short: 'Ask before changes', why: 'Reads run without asking. Writes, moves, deletes, installs and anything Raygent can’t prove is a read wait for you.' },
  { mode: 'full', label: 'Full Access', short: 'Full access', why: 'Reads, writes, deletes and installs in the Workbox run without asking. Publishing, sharing and sending data to someone still ask. Untrusted project code still goes to a Coder container.' },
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

let state = { access: null, error: '', confirmFull: false, busy: false };
let chip, dialog, body, sequence = 0;

async function request(init) {
  const res = await fetch('/api/chat-access', { cache: 'no-store', redirect: 'error', ...init });
  const text = await res.text();
  if (!res.ok) throw new Error(text.trim() || res.statusText);
  return JSON.parse(text);
}

export async function refreshAccess() {
  const seq = ++sequence;
  state.busy = false;
  state.confirmFull = false;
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

async function setLevel(mode) {
  const seq = ++sequence;
  const revision = state.access.revision;
  state.busy = true; paint();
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
  state.busy = false; state.confirmFull = false;
  paint();
}

function paint() {
  if (!chip) return;
  const a = state.access;
  chip.classList.toggle('access-warn', !a || !a.available || a.mode === 'off');
  chip.textContent = a ? SHORT[a.mode] || a.label : 'Access unavailable';
  chip.title = a ? `Chat access on ${a.node}: ${a.label}. /work is ${a.root || 'not set'}.` : 'Chat access: ' + (state.error || 'the selected runner can’t be reached');
  chip.setAttribute('aria-label', chip.title);
  if (!body || !dialog?.querySelector('dialog[open]')) return;
  body.replaceChildren(...content());
}

function content() {
  const a = state.access;
  if (!a) {
    return [el('p', { class: 'notice t-err', role: 'alert', text: state.error || 'The selected runner can’t be reached.' }),
      el('p', { class: 'why', text: 'Nothing runs on this device instead. Check Run tasks on in Settings.' })];
  }
  const where = a.root_kind === 'soldrive' ? 'this runner’s SolDrive' : 'a runner-local folder (no SolDrive on this runner)';
  const out = [
    el('dl', { class: 'access-facts' },
      el('dt', { text: 'Runner' }), el('dd', { id: 'access-node', text: a.node }),
      el('dt', { text: a.mode === 'off' ? 'Proposed /work' : 'Mounted at /work' }), el('dd', {}, el('code', { id: 'access-root', text: a.root || '—' }), ' · ' + where),
      el('dt', { text: 'Read-only' }), el('dd', { text: (a.read_only || []).join(', ') + ((a.read_only || []).includes('Raygent') ? ' (Raygent/Workspace stays writable)' : '') || 'nothing' }),
      el('dt', { text: 'Hidden' }), el('dd', { text: (a.hidden || []).join(', ') || 'nothing' }),
      el('dt', { text: 'Container' }), el('dd', { text: (a.container || '—') + (a.network ? ' · networking on' : ' · offline') })),
  ];
  if (!a.available) out.push(el('p', { class: 'notice t-err', role: 'alert', text: 'Workbox unavailable: ' + (a.reason || 'unknown') }));
  out.push(el('p', { class: 'why', text: 'Applies to every Chat on this runner. File contents used by Chat can reach your model provider. Files persist on the runner. Packages and home survive restarts, but reset when the container is replaced. Reads use a separate offline view.' }));
  if (a.mode === 'off') out.push(el('p', { class: 'notice', role: 'status', text: 'File access is revoked. Choose a level to grant access to this root. Ask Before Changes is recommended.' }));
  const group = el('div', { class: 'access-levels', role: 'radiogroup', 'aria-label': 'Chat access level' });
  for (const l of LEVELS) {
    const on = a.mode === l.mode;
    group.append(el('button', {
      type: 'button', class: 'access-level', role: 'radio', 'aria-checked': on ? 'true' : 'false', 'data-access': l.mode, disabled: state.busy || !a.available || !a.revision,
      onclick: () => {
        if (on) return;
        if (l.mode === 'full') { state.confirmFull = true; paint(); return; }
        setLevel(l.mode);
      },
    }, el('strong', { text: l.label + (on && a.default ? ' (default)' : '') }), el('span', { class: 'why', text: l.why })));
  }
  out.push(group);
  if (state.confirmFull) {
    out.push(el('div', { class: 'access-confirm', role: 'group', 'aria-label': 'Confirm Full Access' },
      el('p', { class: 'why', text: `Full Access lets Chat on ${a.node} change and delete files in ${a.root} and install packages in its container without asking. Raygent’s rules and Sol’s settings stay protected; sharing and sending still ask.` }),
      el('div', { class: 'row-actions' },
        el('button', { type: 'button', class: 'mini', text: 'Cancel', onclick: () => { state.confirmFull = false; paint(); } }),
        el('button', { type: 'button', class: 'mini mini-danger', id: 'access-full-yes', text: 'Turn on Full Access', disabled: state.busy, onclick: () => setLevel('full') }))));
  }
  out.push(el('div', { class: 'row-actions' },
    el('button', { type: 'button', class: 'mini mini-danger', id: 'access-revoke', text: 'Revoke file access', disabled: state.busy || a.mode === 'off', onclick: () => setLevel('off') })));
  out.push(el('p', { class: 'why', text: 'Switching cancels pending approvals. Narrowing or revoking stops Workbox jobs that are still running. Approving one command doesn’t make the programs it starts ask again.' }));
  if (state.error) out.push(el('p', { class: 'notice t-err', role: 'alert', text: state.error }));
  return out;
}

async function open() {
  state.confirmFull = false;
  dialog.show();
  body.replaceChildren(el('p', { class: 'why', role: 'status', text: 'Checking the runner…' }));
  await refreshAccess();
}

function init() {
  const row = document.querySelector('#compose .field-row');
  const runner = document.getElementById('runner-chip');
  if (!row || !runner || document.getElementById('access-chip')) return;
  chip = el('button', { id: 'access-chip', class: 'chip', type: 'button', 'aria-haspopup': 'dialog', text: 'Access…' });
  runner.before(chip);
  dialog = el('sol-dialog', { id: 'access-dialog', heading: 'Chat access' });
  body = el('div', { id: 'access-body', class: 'access-body' });
  dialog.append(body);
  document.body.append(dialog);
  chip.addEventListener('click', open);
  // Chat only: Coder has its own project container and strip.
  const app = document.getElementById('app');
  const showFor = () => { chip.hidden = app?.dataset.mode === 'coder'; };
  new MutationObserver(showFor).observe(app, { attributes: true, attributeFilter: ['data-mode'] });
  // A different runner means a different Workbox and level.
  let lastRunner = runner.textContent;
  new MutationObserver(() => {
    if (runner.textContent === lastRunner) return;
    lastRunner = runner.textContent;
    state.access = null; paint();
    refreshAccess();
  }).observe(runner, { childList: true, characterData: true, subtree: true });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshAccess(); });
  showFor();
  refreshAccess();
}

if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
else init();
