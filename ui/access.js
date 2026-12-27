// Where a chat or task works and how freely (docs/EXECUTION.md): the Host or Podman of the
// selected device, and Read Only, Always Ask or Full Access. Two buttons of the context bar and
// one of a call open the same panel. The device that does the work keeps and enforces both; this
// module shows them and asks it to change them. A device that can't be reached is shown as such,
// never replaced by this one.
import { curMode } from '/chat.js';
import { toast } from '/kit/kit.js';
import { closePop, openPop, popAnchor, popOpen, setPop } from '/pop.js';
import { html, raw, render } from '/sol.js';
import { $, info, state } from '/state.js';

export const LOCATION = { host: 'Host', podman: 'Podman' };
export const ACCESS = { read: 'Read Only', ask: 'Always Ask', full: 'Full Access', off: 'Files and shell off' };
const LEVELS = [
  ['read', 'Looks at files and runs commands that only read. Every change is refused.'],
  ['ask', 'Reads on its own. Asks before each change.'],
  ['full', 'Does the work without asking: commands, files, tools, services, Sol apps. Still asks before it publishes, sends private things out or needs administrator rights.'],
];

const s = { now: null, error: '', busy: '', key: null }; // now: core.AccessState of the open chat, or of new work
let seq = 0;

// A chat that is only in the library goes on as a new one, so the choice for new work holds.
const keyNow = () => (state.libChat ? '' : state.cur || '');
const draft = () => !s.now?.session;

/** place is where the open chat works, or where a new one will: { node, location, access }, or null while the device has not said. */
export function place() {
  if (!s.now || s.key !== keyNow()) return null;
  const d = draft() ? state.draftPlace || {} : {};
  return { node: s.now.node, location: d.location || s.now.location, access: d.access || s.now.mode };
}

/** startPlace is what a new chat or task is started with: exactly what the bar shows. */
export function startPlace() {
  const p = draft() ? place() : null;
  return p ? { location: p.location, access: p.access } : {};
}

// Answers of a device that has no choice to offer: an older Raygent, or none set up yet.
const NO_CHOICE = /update raygent|set up a model|nothing can run/i;

/** placeKnown waits, briefly, until the device has said where new work starts. It throws when that stays unknown, so nothing starts anywhere the bar did not show. */
export async function placeKnown() {
  if (!place()) {
    const wait = (ms) => new Promise((r) => setTimeout(r, ms));
    const end = Date.now() + 4000;
    refreshAccess();
    s.error = '';
    // Another refresh can overtake this one, so what counts is the answer, not whose it is.
    while (!place() && !s.error && Date.now() < end) await wait(40);
  }
  if (place() || NO_CHOICE.test(s.error)) return;
  throw Object.assign(new Error('Nothing was started: the device has not said where this would run.' + (s.error ? ' ' + s.error : '') + ' Try again in a moment.'), { unsent: true });
}

export const placeWords = (p) => [p?.location && LOCATION[p.location], p?.access && ACCESS[p.access]].filter(Boolean).join(' · ');

async function ask(id, change) {
  const res = await fetch('/api/access' + (id ? '?session=' + encodeURIComponent(id) : ''), { cache: 'no-store', redirect: 'error',
    ...(change ? { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(change) } : {}) });
  const text = await res.text();
  if (!res.ok) throw new Error(text.trim() || res.statusText);
  const v = JSON.parse(text);
  if ((v.session || '') !== id) throw new Error('Look at the chat again, then choose.');
  return v;
}

export async function refreshAccess() {
  const key = keyNow(), mine = ++seq;
  if (s.key !== key) { s.now = null; s.error = ''; s.key = key; draw(); }
  try {
    const v = await ask(key);
    if (mine !== seq || key !== keyNow()) return;
    Object.assign(s, { now: v, error: '' });
  } catch (e) {
    if (mine !== seq || key !== keyNow()) return;
    Object.assign(s, { now: null, error: e.message });
  }
  draw();
}

async function choose(change, done) {
  const key = keyNow(), was = s.now;
  if (!was || s.busy || s.key !== key) return;
  s.busy = change.location || change.access || 'new';
  ++seq;
  draw();
  try {
    const v = await ask(key, { ...change, revision: was.revision });
    if (key === keyNow()) Object.assign(s, { now: v, error: '' });
    if (done) toast(done);
    s.busy = '';
    draw();
    return true;
  } catch (e) {
    toast(e.message, { kind: 'error' });
    if (key === keyNow()) { s.busy = ''; await refreshAccess(); }
  }
  s.busy = '';
  draw();
}

// ---------- the panel ----------

const option = (kind, id, on, title, sub, off) => html`<button type="button" class="pop-row place-row" role="radio" aria-checked="${String(on)}" data-pop="${kind}:${id}" ${off || s.busy ? raw('disabled') : ''}>
  <span class="pop-text"><span class="pop-t">${title}</span><span class="pop-sub">${sub}</span></span>${s.busy === id ? html`<span class="spin" aria-hidden="true"></span>` : on ? html`<sol-icon name="check"></sol-icon>` : ''}</button>`;

function panel() {
  const a = s.now, p = place();
  if (!a || !p) {
    return s.error ? html`<p class="notice t-err" role="alert">${s.error}</p><p class="why place-pad">Nothing runs on this device instead.</p>
      <div class="pop-foot"><button type="button" class="mini" data-pop="again">Check again</button></div>` : html`<p class="why place-pad" role="status">Asking the device…</p>`;
  }
  const coder = curMode() === 'coder', isDraft = draft();
  const same = isDraft && p.location === a.location && p.access === a.mode;
  const detail = (l) => (!l.available ? l.reason : l.location === 'podman' && coder ? 'A container of this task alone, with the project at /work and internet access.' : l.detail);
  // The device describes new chats; a new task works on its own project, in its own container.
  const facts = p.location === a.location && !(coder && isDraft), folder = coder && isDraft ? state.coderProject?.path : facts && a.root;
  return html`
    ${!a.available && p.location === a.location ? html`<p class="notice t-err" role="alert">${LOCATION[a.location]} is not ready. ${a.reason || ''}</p>` : ''}
    <p class="pop-label" id="place-where">Works in</p>
    <div class="pop-list" role="radiogroup" aria-labelledby="place-where">${a.locations.map((l) => option('at', l.location, p.location === l.location, l.label, detail(l), !l.available || (a.busy && !isDraft && p.location !== l.location)))}</div>
    ${a.busy && !isDraft ? html`<p class="why place-pad">Work is running, so its place can’t change now.</p>` : ''}
    <p class="pop-label" id="place-how">Access</p>
    <div class="pop-list" role="radiogroup" aria-labelledby="place-how">${LEVELS.map(([m, why]) => option('do', m, p.access === m, ACCESS[m], why))}
      ${p.access === 'off' ? html`<p class="notice" role="status">Files and shell are off here. Choose a level to turn them on.</p>` : ''}</div>
    <details class="ui-fold place-more"><summary>Details</summary><dl class="pop-facts">
      <dt>Device</dt><dd>${a.node}</dd>
      ${folder ? html`<dt>Folder</dt><dd><code>${folder}</code></dd>` : ''}
      ${facts ? html`<dt>Internet</dt><dd>${a.network ? 'On' : 'Off'}</dd>` : ''}
      ${facts && a.container ? html`<dt>Container</dt><dd><code>${a.container}</code></dd>` : ''}
      ${facts && a.read_only?.length ? html`<dt>Read-only</dt><dd>${a.read_only.join(', ')}</dd>` : ''}
      ${facts && a.hidden?.length ? html`<dt>Hidden</dt><dd>${a.hidden.join(', ')}</dd>` : ''}
      ${a.always?.length ? html`<dt>Always allowed</dt><dd>${a.always.map((t) => html`<code>${t}</code> `)}</dd>` : ''}</dl>
      ${a.older ? html`<p class="why place-pad">From before you could choose a place. It stays in its container until you move it.</p>` : ''}
      ${!isDraft ? html`<p class="place-pad"><button type="button" class="linkish" data-pop="do:off">${p.access === 'off' ? 'Stop anything still running again' : 'Turn files and shell off here'}</button></p>` : ''}</details>
    ${isDraft && (!same || a.default) && p.access !== 'off' ? html`<div class="pop-foot"><button type="button" class="mini mini-go" data-pop="new" ${s.busy ? raw('disabled') : ''}>Start all new work like this</button></div>` : ''}`;
}

let starts = 'at';
const startAt = (el) => el.querySelector(`[data-pop^="${starts}:"][aria-checked="true"]`)?.focus({ preventScroll: true });

function openPlace(anchor, first) {
  starts = first;
  const p = place();
  const el = openPop(anchor, { title: p ? 'On ' + p.node : 'Location and access', body: panel(), className: 'pop-place' });
  startAt(el);
  refreshAccess();
  el.addEventListener('click', (e) => {
    const b = e.target.closest('[data-pop]');
    if (!b || b.disabled) return;
    const [kind, v] = b.dataset.pop.split(':'), key = kind === 'at' ? 'location' : 'access';
    if (kind === 'again') refreshAccess();
    else if (kind === 'new') { const at = place(); choose({ location: at.location, access: at.access }, 'New chats and tasks start with ' + placeWords(at) + '.').then((ok) => { if (ok) closePop(); draw(); }); }
    else if (place()?.[key] === v && v !== 'off') closePop();
    else if (draft()) { state.draftPlace = { ...state.draftPlace, [key]: v }; draw(); }
    else choose({ [key]: v });
  });
}

// ---------- the buttons ----------

function put(el, body, title, warn) {
  if (el._was !== body.value) { el._was = body.value; render(el, body); }
  if (el.title !== title) { el.title = title; el.setAttribute('aria-label', title); }
  el.classList.toggle('access-warn', !!warn);
}

function draw() {
  const p = place(), at = $('location-chip'), how = $('access-chip'), spoken = $('call-place');
  const hide = !p && !s.error;
  at.hidden = hide;
  how.hidden = hide || !p;
  const sick = s.error || (s.now && !s.now.available && p?.location === s.now.location);
  if (!hide) {
    put(at, html`<sol-icon name="device"></sol-icon><span class="ctx-t">${p ? LOCATION[p.location] : 'Access unavailable'}</span>`,
      p ? `Works in ${LOCATION[p.location]} on ${p.node}` : 'Location and access: ' + s.error, sick);
    if (p) put(how, html`<sol-icon name="lock"></sol-icon><span class="ctx-t">${ACCESS[p.access]}</span>`, `Access: ${ACCESS[p.access]}`, p.access === 'off');
  }
  spoken.hidden = !p;
  if (p) spoken.textContent = `On ${p.node} · ${placeWords(p)}`;
  const anchor = popOpen() && popAnchor();
  if (anchor === at || anchor === how || anchor === spoken) {
    const el = setPop(anchor, panel());
    // Opened before the device had answered: the keyboard starts at the choice once it is there.
    if (el && !el.contains(document.activeElement)) startAt(el);
  }
}

$('location-chip').addEventListener('click', () => openPlace($('location-chip'), 'at'));
$('access-chip').addEventListener('click', () => openPlace($('access-chip'), 'do'));
$('call-place').addEventListener('click', () => openPlace($('call-place'), 'at'));

/** syncPlace follows the open chat; renderHead calls it. */
let was = null, host;
export function syncPlace() {
  if (state.settings && host !== state.settings.host) {
    if (host !== undefined) state.draftPlace = null; // another device: its own choice for new work
    host = state.settings.host;
  }
  const now = [keyNow(), state.settings?.host || '', info()?.location || '', info()?.access || '', info()?.state === 'running'].join('\n');
  if (now === was) return;
  was = now;
  refreshAccess();
}
document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshAccess(); });
