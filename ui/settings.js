// Settings and the model forms.
import { appearancePanel, setAppearance } from '/appearance.js';
import { keepDraft, renderHead } from '/chat.js';
import { gptFollow, gptSection, loadGPT } from '/chatgpt.js';
import { chatToolsPanel, loadGrants } from '/files.js';
import { toast } from '/kit/kit.js';
import { Catalogs, agentIcon, agentName, normBase } from '/lib.js';
import {
  $mm, catalogMessage, closeModelMenu, hostOf, models, placeModelMenu, renderModels
} from '/models.js';
import { showPage } from '/pages.js';
import { reader } from '/readaloud.js';
import { runnerPanel } from '/runners.js';
import { call, html, raw, render } from '/sol.js';
import { speechSetup, stopSpeechPreview } from '/speech.js';
import { $, $notes, fail, state } from '/state.js';
import { renderTimeline } from '/timeline.js';
import { endCall, voice } from '/voice.js';

// ---------- status ----------

export async function loadStatus() {
  try { state.status = await call('raygent.status', {}); } catch (e) { fail(e); return null; }
  const s = state.status;
  const notes = [];
  if (s.note) notes.push(html`<p class="note">${s.note}${s.model_configured ? '' : html` <button type="button" class="linkish" data-open-setup>${s.remote ? 'Check runner' : 'Set up a model'}</button>`}</p>`);
  if (!s.model_configured && !s.note) notes.push(html`<p class="note">No model is set up, so tasks can't run. Add <code>[models.main]</code> to the agent's config.toml and its key to secrets.toml.</p>`);
  render($notes, html`${notes}`);
  return s;
}

// ---------- settings ----------

// Settings is a list of sections beside one open section; on a phone the list is the first
// screen and a section slides over it. Every section stays in the page, so a form keeps what
// was typed while another is open.
const SECTIONS = [
  ['runner', 'Runner', 'device'], ['model', 'Models', 'bolt'], ['general', 'Appearance', 'sun'], ['voice', 'Voice', 'play'], ['tools', 'Tools & approvals', 'lock'],
  ['notices', 'Notifications', 'bell'], ['instructions', 'Instructions', 'edit'], ['rules', 'Rules', 'file'], ['about', 'About', 'info'],
];
let section = 'runner', has = [];
const NARROW = matchMedia('(max-width: 760px)');

/** showSection opens one section. listed is false when a phone should show the list instead. */
function showSection(name, deep = true) {
  if (name !== "voice" || !deep) stopSpeechPreview();
  if (!has.includes(name)) name = has[0] || 'runner';
  section = name;
  $('settings').dataset.level = deep ? 'section' : 'list';
  for (const el of $('settings-body').children) if (el.dataset.section) el.hidden = el.dataset.section !== name;
  for (const b of $('settings-nav').children) b.setAttribute('aria-current', b.dataset.set === name ? 'page' : 'false');
  $('settings-title').textContent = NARROW.matches && deep ? SECTIONS.find((s) => s[0] === name)?.[1] || 'Settings' : 'Settings';
}

export function showStatus() { openSettings(state.status?.remote || state.settings?.client_only ? 'runner' : 'model'); }

export async function openSettings(name = '') {
  showPage('settings');
  if (name) section = name;
  const deep = !!name || !NARROW.matches;
  $('settings').dataset.level = deep ? 'section' : 'list';
  await Promise.all([loadStatus(), loadSettings(false)]);
  renderSettings();
  showSection(section, deep);
  $('settings-scroll').scrollTop = 0;
}

document.addEventListener('leavepage', (e) => {
  if (e.detail !== 'settings') return;
  stopSpeechPreview();
  const key = $('settings-body').querySelector('[data-runner-model] [name=key]');
  if (key) key.value = '';
});

/** settingsBack goes from a section to the list on a phone, else back to the chat. */
export function settingsBack() {
  if (NARROW.matches && $('settings').dataset.level === 'section') { showSection(section, false); return; }
  showPage('chat');
}

$('settings-nav').addEventListener('click', (e) => {
  const b = e.target.closest('[data-set]');
  if (!b) return;
  showSection(b.dataset.set);
  $('settings-scroll').scrollTop = 0;
});
NARROW.addEventListener('change', () => { if (!$('settings').hidden) showSection(section); });

/** chooseRunner makes a paired device (or 'local', or '' for automatic) run tasks from now on. */
export async function chooseRunner(id, name) {
  if (state.files.length) {
    renderSettings();
    toast('Send or remove attached files before changing runners.');
    return;
  }
  try {
    keepDraft();
    reader.stop();
    if (voice.on) endCall();
    state.settings = await call('raygent.save_settings', { host: { id, name } });
    toast(state.settings.host ? `Runner selected · ${state.settings.host_name}` : state.settings.client_only ? 'Checking paired computers…' : 'Using this device.');
    setTimeout(() => location.reload(), 500);
  } catch (err) { fail(err); }
}

// iconDataURL turns a chosen image into a square PNG data URL, cropped to the centre and
// scaled to 128 px (96 px if that is still too big for the core's 48 KB cap).
async function iconDataURL(file) {
  if (file.size > 20 << 20) throw new Error('Choose a picture under 20 MB.');
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = url;
    await img.decode().catch(() => { throw new Error('That file is not a picture this browser can read.'); });
    const side = Math.min(img.naturalWidth, img.naturalHeight);
    if (!side) throw new Error('That picture is empty.');
    for (const size of [128, 96, 64]) {
      const c = document.createElement('canvas');
      c.width = c.height = size;
      c.getContext('2d').drawImage(img, (img.naturalWidth - side) / 2, (img.naturalHeight - side) / 2, side, side, 0, 0, size, size);
      const out = c.toDataURL('image/png');
      if (out.length * 3 / 4 < 46 << 10) return out;
    }
    throw new Error('That picture is too detailed to keep small. Try a simpler one.');
  } finally { URL.revokeObjectURL(url); }
}

// showAgentIcon puts the agent's picture in the tab (favicon) and the call view.
export function showAgentIcon() {
  const src = agentIcon(state.settings);
  const link = document.querySelector('link[rel="icon"]');
  if (link && link.getAttribute('href') !== src) link.setAttribute('href', src);
  const face = $('call-face');
  if (face && face.getAttribute('src') !== src) face.setAttribute('src', src);
}

export async function loadSettings(show = true) {
  const [settings] = await Promise.all([call('raygent.settings', {}).catch(() => null), loadGrants()]);
  state.settings = settings;
  showAgentIcon();
  if (state.settings?.client_only || state.settings?.host) state.gpt = null;
  else await loadGPT();
  renderHead();
  if (!show) return;
  renderSettings();
}

// Anthropic's and Google's own addresses select their own APIs; every other one speaks OpenAI's.
export const PROVIDERS = [
  ['OpenAI', 'https://api.openai.com/v1'],
  ['Anthropic', 'https://api.anthropic.com'],
  ['Google Gemini', 'https://generativelanguage.googleapis.com'],
  ['OpenRouter', 'https://openrouter.ai/api/v1'],
  ['Groq', 'https://api.groq.com/openai/v1'],
  ['DeepSeek', 'https://api.deepseek.com/v1'],
  ['Mistral', 'https://api.mistral.ai/v1'],
  ['Ollama (this machine)', 'http://127.0.0.1:11434/v1'],
  ['LM Studio (this machine)', 'http://127.0.0.1:1234/v1'],
];
const nativeAPI = (url) => /^https:\/\/(api\.anthropic\.com|generativelanguage\.googleapis\.com)\/*$/i.test(String(url || '').trim());
export function protocolFields(m, remote = false) {
  const choices = (values, selected) => values.map(([value, label]) =>
    html`<option value="${value}" ${selected === value ? raw('selected') : ''}>${label}</option>`);
  const keep = remote ? [['', 'Keep saved or use default']] : [];
  return html`<details class="fold"><summary>Reasoning and protocol</summary><div class="fold-body">
  <label class="api-row" ${nativeAPI(m?.base_url) ? raw('hidden') : ''}>API protocol<select name="api" class="select">
    ${choices([...keep, ['auto', 'Automatic'], ['responses', 'Responses'], ['chat', 'Chat Completions']], remote ? '' : m?.api || 'auto')}
  </select></label>
  <label>Reasoning effort<select name="reasoning_effort" class="select">
    ${choices([...keep, ['default', 'Model default'], ...['none','minimal','low','medium','high','xhigh','max'].map(v => [v, v])], remote ? '' : m?.reasoning_effort || 'default')}
  </select></label>
  <p class="why">Automatic uses Responses for known OpenAI reasoning models on api.openai.com/v1 and Chat Completions elsewhere. Choose Model default if unsure which efforts the model supports.</p></div></details>`;
}

function protocolValues(data) {
  return {api: data.get('api') || undefined, reasoning_effort: data.get('reasoning_effort') || undefined};
}

function resetProtocol(f) {
  f.elements.namedItem('api').selectedIndex = 0;
  f.elements.namedItem('reasoning_effort').selectedIndex = 0;
}

// A model form: provider, endpoint, a searchable model picker that lists what THIS form's
// endpoint advertises (raygent.models with base_url), and the key. Cheap can use the main model.
function modelForm(role, m) {
  const main = role === 'main';
  const url = m?.base_url || (main ? 'https://api.openai.com/v1' : '');
  const known = PROVIDERS.find((p) => p[1] === url);
  const model = m?.model || '';
  return html`<form class="setup" data-role="${role}" data-saved-base="${m?.base_url || ''}" data-saved-model="${model}" autocomplete="off">
    <label>Provider<select name="provider" class="select" data-provider>
      ${!main ? html`<option value="" ${!url ? raw('selected') : ''}>Same as the main model</option>` : ''}
      ${PROVIDERS.map(([n, u]) => html`<option value="${u}" ${u === url ? raw('selected') : ''}>${n}</option>`)}
      <option value="custom" ${url && !known ? raw('selected') : ''}>${url && !known && m?.provider && m.provider !== 'chatgpt' ? `Other (${m.provider} API)` : 'Other (OpenAI-compatible)'}</option>
    </select></label>
    <label class="ep-row">Endpoint<input name="base_url" type="url" ${main ? raw('required') : ''} value="${url}" data-endpoint></label>
    <div class="pick-field">
      <span class="pick-label" id="pick-${role}-label">Model</span>
      <div class="pick-row">
        <button type="button" class="select picker" data-picker="${role}" aria-haspopup="listbox" aria-labelledby="pick-${role}-label pick-${role}-value"><span id="pick-${role}-value" class="picker-value"></span></button>
        <button type="button" class="icon-btn" data-refresh="${role}" aria-label="Refresh the model list" title="Refresh the model list"><sol-icon name="refresh"></sol-icon></button>
      </div>
      <input name="model" class="manual" aria-labelledby="pick-${role}-label" placeholder="The model's exact name" value="${model}" hidden spellcheck="false">
      <p class="why pick-status" role="status" data-status="${role}"></p>
    </div>
    ${protocolFields(m)}
    <label class="key-row">API key<input name="key" type="password" data-key placeholder="${m ? 'Leave empty to keep the current key' : main ? 'sk-…' : 'Empty: use the main key'}"></label>
    ${(m?.solcrypt ?? m?.raypass) ? html`<p class="why">The key is in SolCrypt, so every device uses it.</p>` : ''}
    <label class="check"><input type="checkbox" name="solcrypt" ${(m?.solcrypt ?? m?.raypass) || (!m && state.settings?.soldrive) ? raw('checked') : ''}>
      <span>Keep the key in SolCrypt: encrypted, and on all your devices</span></label>
    <div class="row-actions"><button type="submit" class="save">Save${main ? ' and restart the agent' : ''}</button>
    ${!main && m ? html`<button type="button" class="mini" data-drop-cheap>Use the main model</button>` : ''}</div>
  </form>`;
}

// ---------- the settings model pickers ----------

export const cats = new Catalogs((args) => call('raygent.models', args));
const manual = {}; // role → typing the model by hand
const formOf = (role) => $('settings-body').querySelector(`form.setup[data-role="${role}"]`);
export const formModel = (f) => f.querySelector('[name=model]').value.trim();
const formBase = (f) => normBase(f.querySelector('[name=base_url]').value);
const usesMain = (f) => f.dataset.role === 'cheap' && f.querySelector('[data-provider]').value === '';
export function setFormModel(f, name) {
  f.querySelector('[name=model]').value = name;
  updatePicker(f);
}

export function setManual(f, on) {
  manual[f.dataset.role] = on;
  updatePicker(f);
  if (on) f.querySelector('[name=model]').focus();
}

// updatePicker shows the form's model and the state of its endpoint's list, in place (a
// re-render would lose what was typed into the form).
function updatePicker(f) {
  if (!f) return;
  const role = f.dataset.role, c = cats.state[role], model = formModel(f), same = usesMain(f);
  const man = !!manual[role] && !same;
  const btn = f.querySelector('[data-picker]'), input = f.querySelector('[name=model]');
  btn.hidden = man;
  input.hidden = !man;
  btn.disabled = same;
  f.querySelector('[data-refresh]').disabled = same;
  f.querySelector('.ep-row').hidden = same;
  f.querySelector('.key-row').hidden = same;
  f.querySelector('.fold').hidden = same;
  f.querySelector('.api-row').hidden = nativeAPI(f.querySelector('[name=base_url]').value);
  f.querySelector('label.check').hidden = same;
  if (same) input.value = '';
  f.querySelector('.picker-value').textContent = same ? 'The main model' : model || 'Choose a model';
  btn.classList.toggle('is-empty', !model && !same);
  let status = '';
  if (same) status = 'Cheap work uses the main model and its key.';
  else if (man) status = 'Typing the name by hand.';
  else if (!c || c.loading) status = c ? `Asking ${hostOf(c.base)} for its models…` : '';
  else if (c.error) status = catalogMessage(c);
  else if (!c.models.length) status = `${hostOf(c.base)} listed no models.`;
  else if (model && !c.models.includes(model)) status = `${hostOf(c.base)} doesn't list ${model}; it is kept as chosen.`;
  else status = `${c.models.length} model${c.models.length === 1 ? '' : 's'} from ${hostOf(c.base)}.`;
  const st = f.querySelector('[data-status]');
  st.textContent = status;
  st.innerHTML += man ? ' <button type="button" class="linkish" data-picker-list>Choose from the list</button>' : '';
  if (!$mm.hidden && models.picker?.role === role) renderModels();
}

// refreshCatalog lists the models of the form's endpoint now. Only the key typed into this
// form goes with it; otherwise the server uses a saved key only for its own saved endpoint.
export async function refreshCatalog(role, f = formOf(role), force = false) {
  if (!f || usesMain(f)) { updatePicker(f); return; }
  const base = formBase(f);
  if (!/^https?:\/\/./.test(base)) { cats.select(role, base); updatePicker(f); return; }
  if (!force && cats.state[role]?.base === base && !cats.state[role].error) { updatePicker(f); return; }
  const key = f.querySelector('[name=key]').value.trim();
  const p = cats.load(role, base, key);
  updatePicker(f);
  if (await p) updatePicker(formOf(role));
}

function openPicker(f, anchor) {
  models.picker = { role: f.dataset.role, form: f, anchor };
  $('model-filter').value = '';
  models.sel = 0;
  renderModels();
  placeModelMenu(anchor, false);
  $('model-filter').focus();
  refreshCatalog(f.dataset.role, f);
}

let endpointTimer = 0;
$('settings-body').addEventListener('input', (e) => {
  if (e.target.name === 'base_url' && e.target.form?.elements.namedItem('api')) resetProtocol(e.target.form);
  if (e.target.name === 'base_url' && e.target.form?.hasAttribute('data-runner-model')) {
    e.target.form.elements.namedItem('key').value = '';
    e.target.form.querySelector('.api-row').hidden = nativeAPI(e.target.value);
  }
  const f = e.target.closest('form.setup');
  if (!f) return;
  if (e.target.matches('[data-endpoint]')) {
    // A key typed for the earlier endpoint is not sent to this one.
    const k = f.querySelector('[name=key]');
    if (k.value && normBase(e.target.value) !== (f.dataset.keyFor || '')) k.value = '';
    cats.select(f.dataset.role, formBase(f));
    updatePicker(f);
    clearTimeout(endpointTimer);
    endpointTimer = setTimeout(() => refreshCatalog(f.dataset.role, f), 600);
  }
  if (e.target.matches('[data-key]')) f.dataset.keyFor = formBase(f);
  if (e.target.matches('[name=model]')) updatePicker(f);
});

$('settings-body').addEventListener('click', (e) => {
  const pk = e.target.closest('[data-picker]');
  if (pk) {
    e.stopPropagation();
    const f = pk.closest('form');
    if (!$mm.hidden && models.picker?.form === f) { closeModelMenu(); return; }
    openPicker(f, pk);
    return;
  }
  const rf = e.target.closest('[data-refresh]');
  if (rf) { refreshCatalog(rf.dataset.refresh, rf.closest('form'), true); return; }
  if (e.target.closest('[data-picker-list]')) { const f = e.target.closest('form'); setManual(f, false); openPicker(f, f.querySelector('[data-picker]')); }
}, true);

$('settings-body').addEventListener('keydown', (e) => {
  const pk = e.target.closest('[data-picker]');
  if (pk && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) { e.preventDefault(); openPicker(pk.closest('form'), pk); }
});

export function renderSettings() {
  const s = state.status || {}, st = state.settings;
  const parts = st ? sections(s, st) : { general: appearancePanel(), about: html`<section class="sec"><h2>Settings unavailable</h2><p class="why">Reopen Settings to try again.</p></section>` };
  has = SECTIONS.map((x) => x[0]).filter((k) => parts[k]);
  render($('settings-nav'), html`${SECTIONS.filter((x) => parts[x[0]]).map(([k, title, icon]) => html`<button type="button" class="set-item" data-set="${k}"><sol-icon name="${icon}"></sol-icon><span>${title}</span><span class="set-v">${brief(k, s, st || {})}</span><sol-icon class="set-c" name="chevron"></sol-icon></button>`)}`);
  render($('settings-body'), html`${has.map((k) => html`<div class="set-page" data-section="${k}">${parts[k]}</div>`)}`);
  afterSettingsRender();
  showSection(section, $('settings').dataset.level !== 'list');
}

// brief is the current value shown beside a section's name on a phone.
function brief(k, s, st) {
  return { runner: st.host_name || (st.client_only ? 'Choose' : 'This device'), model: s.model_configured ? s.model : s.remote ? '' : 'Set up', general: { auto: 'System', light: 'Light', dark: 'Dark', sol: 'Sol' }[document.documentElement.dataset.appearance] || '',
    tools: st.auto ? 'Auto mode' : '', notices: st.notify ? 'On' : 'Off', about: s.version || '' }[k] || '';
}

function sections(s, st) {
  const sb = s.sandbox || {}, own = !st.client_only && !st.host; // this device runs the tasks
  st.rules ??= [];
  const sel = state.ruleSel && st.rules.find((r) => r.name === state.ruleSel) ? state.ruleSel : (st.rules[0]?.name || '');
  const rf = st.rules.find((r) => r.name === sel);
  const tools = chatToolsPanel();
  return {
    runner: html`${runnerPanel(st, s)}
    ${globalThis.RaygentAndroid ? html`<section class="sec"><h2>Sol on this phone</h2>
      ${RaygentAndroid.solConnected() && RaygentAndroid.solNeedsReconnect && RaygentAndroid.solNeedsReconnect()
        ? html`<p class="why">Connected, but Sol has not allowed Raygent to reach your other devices yet, so chats and tasks on your computers can't be opened from this phone. Reconnect and allow it.</p>
          <div class="row-actions"><button type="button" class="save" data-sol="on">Reconnect to Sol</button><button type="button" class="mini" data-sol="off">Disconnect</button></div>`
        : RaygentAndroid.solConnected()
        ? html`<p class="why">Connected. Raygent can find your paired computers.</p>
          <div class="row-actions"><button type="button" class="mini" data-sol="off">Disconnect</button></div>`
        : html`<p class="why">Connect to Sol to find your computers and use their configured models.</p>
          <div class="row-actions"><button type="button" class="save" data-sol="on">Connect to Sol</button></div>`}
    </section>` : ''}`,
    model: own ? html`<section class="sec"><h2>Main model</h2>
      <p class="why">Answers in chats and Coder. Keys stay on this device.</p>
      ${modelForm('main', st.main)}</section>
    <section class="sec"><h2>Cheap model</h2>
      <p class="why">Optional. Learns memory and skills and writes summaries.</p>
      ${modelForm('cheap', st.cheap)}
    </section>
    ${gptSection()}` : '',
    general: html`${appearancePanel()}
    <section class="sec"><h2>Agent</h2>
      <p class="why">Shown in chats, calls and the browser tab.</p>
      <div class="agent-face-row"><img class="agent-face" src="${agentIcon(st)}" alt="The agent's picture">
        <label class="mini">Choose picture<input id="agent-icon-file" type="file" accept="image/png,image/jpeg,image/webp,image/gif" hidden></label>
        ${st.agent_icon ? html`<button id="agent-icon-clear" class="mini" type="button">Use Raygent's mark</button>` : ''}</div>
      <form id="agent-name" class="explain"><input name="name" maxlength="40" placeholder="Raygent" value="${st.agent_name || ''}" aria-label="Agent name"><button type="submit" class="mini mini-go">Save</button></form>
    </section>`,
    voice: html`<section class="sec">
      <h2>Speaking voice</h2>
      <form data-speech-settings>
        <label class="set-field">Model and language
          <select class="select" data-speech-model disabled></select>
        </label>
        <label class="set-field">Voice
          <select class="select" data-speech disabled></select>
        </label>
        <p class="why" data-speech-note role="status">Checking the selected runner…</p>
        <div class="row-actions">
          <button type="button" class="mini" data-speech-preview disabled>Preview</button>
          <button type="submit" class="save" data-speech-save disabled>Save voice</button>
          <button type="button" class="mini" data-speech-retry hidden>Check again</button>
        </div>
        <p class="why">Preview uses the selected runner. Install compatible model packs on that runner to add languages.</p>
      </form>
    </section>`,
    tools: own || String(tools?.value ?? tools).trim() ? html`${tools}
    ${own ? html`<section class="sec"><h2>Coder and approvals</h2>
      <label class="switch"><input type="checkbox" data-setting="auto" ${st.auto ? raw('checked') : ''} ${st.auto_locked ? raw('disabled') : ''}>
        <span><strong>Auto mode</strong>
        <span class="why">Don't stop to ask about steps your rules mark for review. Denied steps stay denied.${st.auto_locked ? ' Turned on when Raygent was started.' : ''}</span></span></label>
      <p class="why">Each Coder task mounts only your project at /work. New tasks include curl and outbound internet unless the runner explicitly disables it. Existing offline tasks keep their packages and stay offline. For internet, start a new task with the same folder and reinstall dependencies.</p>
    </section>` : ''}` : '',
    notices: st.sol && !st.client_only ? html`<section class="sec"><h2>Task notifications</h2>
      <label class="set-field">Send notices from this host to
      <select class="select" data-notices>
        <option value="off" ${!st.notify ? raw('selected') : ''}>Off</option>
        <option value="" ${st.notify && !st.notify_device ? raw('selected') : ''}>This device</option>
        ${(st.devices || []).map((d) => html`<option value="${d.id}" ${st.notify && st.notify_device === d.id ? raw('selected') : ''}>${d.name || d.id}</option>`)}
      </select></label>
      <p class="why">Remote notices need both devices online and notifications allowed in Sol on the receiving device. No offline queue. Tap a notice to open the chat.</p>
    </section>` : '',
    instructions: own ? html`<section class="sec"><h2>Instructions</h2>
      <p class="why">AGENT.md: standing instructions read at the start of every session.</p>
      <form id="agentmd" class="editor"><textarea name="text" rows="14" spellcheck="false" aria-label="Instructions">${st.agent_md}</textarea>
        <div class="row-actions"><button type="submit" class="save">Save instructions</button></div></form>
    </section>` : '',
    rules: own ? html`<section class="sec"><h2>Rules</h2>
      <p class="why">What the agent may do. A save is checked first, against the rule tests too; a broken ruleset is never kept.</p>
      <div class="tabs" role="tablist">${st.rules.map((r) => html`<button type="button" role="tab" class="tab" aria-selected="${r.name === sel ? 'true' : 'false'}" data-rulefile="${r.name}">${r.name}</button>`)}</div>
      ${rf ? html`<form id="rulefile" class="editor" data-name="${rf.name}"><textarea name="text" rows="16" spellcheck="false" class="code" aria-label="${rf.name}">${rf.text}</textarea>
        <div class="row-actions"><button type="submit" class="save">Save ${rf.name}</button></div></form>` : ''}</section>
      <section class="sec"><h2>Why is a call allowed?</h2>
      <form id="explain" class="explain"><input name="call" aria-label="A call to explain" placeholder="e.g. write ~/.ssh/config, shell, fetch example.com" value="${state.explainCall || ''}"><button type="submit" class="mini mini-go">Explain</button></form>
      ${state.explainOut ? html`<pre class="item-body">${state.explainOut}</pre>` : ''}
    </section>` : '',
    about: html`<section class="sec"><h2>About</h2>
      <dl class="facts">
        <dt>Node</dt><dd>${s.node || ''}</dd>
        <dt>Version</dt><dd>${s.version || ''}</dd>
        <dt>Model</dt><dd>${s.model_configured ? (s.model || 'set up') : 'not set up'}</dd>
        ${own ? html`<dt>Shell</dt><dd>${sb.available ? (sb.reason || 'on') : 'off'}</dd>` : ''}
      </dl>
    </section>
    <section class="sec"><h2>Keyboard</h2><dl class="facts keys">
      ${[['Ctrl K', 'Search'], ['Ctrl Shift O', 'New chat'], ['Ctrl B', 'Show or hide history'], ['Enter', 'Send'], ['Ctrl Enter', 'Send when the running task is done'], ['Shift Enter', 'New line'], ['Esc', 'Close the open panel']].map(([k, v]) => html`<dt><kbd>${k}</kbd></dt><dd>${v}</dd>`)}
    </dl></section>`,
  };
}

function afterSettingsRender() {
  const speech = $('settings-body').querySelector('[data-speech-settings]');
  if (speech) speechSetup(speech);
  for (const f of $('settings-body').querySelectorAll('form.setup')) {
    cats.select(f.dataset.role, usesMain(f) ? '' : formBase(f));
    updatePicker(f);
    refreshCatalog(f.dataset.role, f);
  }
}

$('status-btn').addEventListener('click', () => openSettings());
$('settings-back').addEventListener('click', settingsBack);
$('settings-body').addEventListener('change', async (e) => {
  const t = e.target;
  if (t.name === 'credential' && t.form?.hasAttribute('data-runner-model')) {
    const key = t.form.elements.namedItem('key');
    key.value = '';
    key.disabled = t.value !== 'new';
    key.required = !key.disabled;
    key.closest('label').hidden = key.disabled;
    return;
  }
  if (t.id === 'agent-icon-file') {
    const file = t.files?.[0];
    t.value = '';
    if (!file) return;
    try {
      state.settings = await call('raygent.save_settings', { agent_icon: await iconDataURL(file) });
      showAgentIcon();
      toast('Picture saved.');
      renderSettings();
      renderTimeline();
    } catch (err) { fail(err); }
    return;
  }
  if (t.matches('[data-appearance-choice]')) { setAppearance(t.value); return; }
  if (t.dataset.notices !== undefined) {
    try {
      state.settings = await call('raygent.save_settings', t.value === 'off' ? {notify: false} : {notify: true, notify_device: t.value});
      toast('Notification setting saved.');
    } catch (err) { fail(err); renderSettings(); }
    return;
  }
  if (t.dataset.host !== undefined) {
    await chooseRunner(t.value, t.selectedOptions[0]?.dataset.name || '');
    return;
  }
  if (t.dataset.runnerProvider !== undefined) {
    const f = t.form, url = f.elements.namedItem('base_url');
    if (t.value) url.value = t.value; else { url.value = ''; url.focus(); }
    url.dispatchEvent(new Event('input', { bubbles: true }));
    return;
  }
  if (t.dataset.provider !== undefined) {
    const f = t.closest('form'), url = f.querySelector('[name=base_url]');
    if (t.value !== 'custom') url.value = t.value;
    if (t.value === 'custom') { url.value = ''; url.focus(); }
    resetProtocol(f);
    // A new provider: its own list, and no key typed for the one before.
    const k = f.querySelector('[name=key]');
    if (normBase(url.value) !== (f.dataset.keyFor || '')) k.value = '';
    cats.select(f.dataset.role, formBase(f));
    if ($mm.hidden === false && models.picker?.form === f) { $mm.hidden = true; models.picker = null; }
    refreshCatalog(f.dataset.role, f);
    return;
  }
  if (t.dataset.key !== undefined) {
    const f = t.closest('form');
    if (t.value.trim()) refreshCatalog(f.dataset.role, f, true);
  }
  if (!t.dataset.setting) return;
  try {
    state.settings = await call('raygent.save_settings', { [t.dataset.setting]: t.checked });
    toast(t.checked ? `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} on. The agent restarted.` : `${t.dataset.setting === 'shell' ? 'Shell' : 'Auto mode'} off. The agent restarted.`);
    await loadStatus();
    renderSettings();
  } catch (err) { fail(err); t.checked = !t.checked; }
});

globalThis.raygentSolResult = (msg) => toast(msg, { kind: 'error' });
$('settings-body').addEventListener('click', async (e) => {
  if (e.target.closest('[data-check-voice-control]')) {
    if (state.settings?.host && !state.settings.host_auto) globalThis.RaygentAndroid?.checkVoiceControl?.(state.settings.host);
    return;
  }
  if (e.target.closest('[data-discover]')) {
    const select = $('settings-body').querySelector('[data-host]');
    select.value = '';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    return;
  }
  if (e.target.closest('#agent-icon-clear')) {
    try {
      state.settings = await call('raygent.save_settings', { agent_icon: '' });
      showAgentIcon();
      toast("The agent uses Raygent's mark again.");
      renderSettings();
      renderTimeline();
    } catch (err) { fail(err); }
    return;
  }
  const sb = e.target.closest('[data-sol]');
  if (sb && globalThis.RaygentAndroid) {
    if (sb.dataset.sol === 'on') RaygentAndroid.connectSol(); else RaygentAndroid.disconnectSol();
    return;
  }
  const gb = e.target.closest('[data-gpt]');
  if (gb) {
    gb.disabled = true;
    try {
      if (gb.dataset.gpt === 'login') {
        const { url } = await call('raygent.chatgpt_login', {});
        window.open(url, '_blank', 'noopener');
        await loadGPT();
        renderSettings();
        gptFollow();
      } else {
        state.gpt = await call('raygent.chatgpt_logout', {});
        toast('Signed out of ChatGPT; the sign-in was revoked and its tokens deleted on this device.');
        await loadStatus();
        renderSettings();
      }
    } catch (err) { fail(err); await loadGPT(); renderSettings(); }
    return;
  }
  const tab = e.target.closest('[data-rulefile]');
  if (tab) { state.ruleSel = tab.dataset.rulefile; renderSettings(); return; }
  if (e.target.closest('[data-drop-cheap]')) {
    try { await call('raygent.setup', { role: 'cheap', base_url: '', model: '' }); toast('The cheap model now uses the main model.'); await loadSettings(); } catch (err) { fail(err); }
  }
});

$('settings-body').addEventListener('submit', async (e) => {
  const gf = e.target.closest('[data-gpt-use]');
  if (gf) {
    e.preventDefault();
    try {
      state.gpt = await call('raygent.chatgpt_use', { role: 'main', model: new FormData(gf).get('model') });
      toast('The main model now uses your ChatGPT plan. The agent restarted.');
      await loadSettings();
      await loadStatus();
    } catch (err) { fail(err); }
    return;
  }
  e.preventDefault();
  const f = e.target, data = new FormData(f);
  const btn = f.querySelector('button[type=submit]');
  if (btn) btn.disabled = true;
  try {
    if (f.hasAttribute('data-runner-model')) {
      const device = f.dataset.runnerModel, chooser = $('settings-body').querySelector('[data-host]');
      const status = f.querySelector('[role=status]');
      if (!chooser || chooser.disabled || state.settings.host !== device || chooser.value !== (state.settings.host_auto ? '' : device)) {
        status.textContent = 'Runner changed. Reopen Settings.';
        return;
      }
      chooser.disabled = true;
      status.textContent = 'Saving on the selected runner…';
      const body = JSON.stringify({device, ...protocolValues(data), base_url:data.get('base_url'), model:data.get('model'),
        key:data.get('key') || '', reuse:data.get('credential') === 'reuse'});
      f.elements.namedItem('key').value = '';
      try {
        const res = await fetch('/api/runner-model', {method:'POST', redirect:'error', headers:{
          'Content-Type':'application/json', 'X-Raygent-Settings':'model'}, body});
        if (res.status !== 204) throw new Error();
      } catch {
        status.textContent = 'Save unconfirmed. Check Sol manager permission, pairing, runner version and endpoint. Reuse needs the exact saved URL and an unlocked credential.';
        return;
      } finally { chooser.disabled = false; }
      toast('Model saved on ' + state.settings.host_name + '.');
      await Promise.all([loadStatus(), loadSettings()]);
    } else if (f.classList.contains('setup')) {
      if (f.dataset.role === 'main' && !String(data.get('model')).trim()) { toast('Choose a model, or enter its name by hand.', { kind: 'error' }); f.querySelector('[data-picker]:not([hidden]), [name=model]:not([hidden])')?.focus(); return; }
      await call('raygent.setup', { role: f.dataset.role, ...protocolValues(data), base_url: data.get('base_url'), model: data.get('model'), key: data.get('key'), solcrypt: data.get('solcrypt') === 'on' });
      toast('Model saved. The agent restarted.');
      await Promise.all([loadStatus(), loadSettings()]);
    } else if (f.id === 'agent-name') {
      state.settings = await call('raygent.save_settings', { agent_name: data.get('name') });
      toast(`Saved. The agent is ${agentName(state.settings)}.`);
      renderTimeline();
    } else if (f.id === 'workdir') {
      state.settings = await call('raygent.save_settings', { workdir: data.get('dir') });
      toast('Working folder saved. The agent restarted there.');
      renderSettings();
    } else if (f.id === 'agentmd') {
      state.settings = await call('raygent.save_settings', { agent_md: data.get('text') });
      toast('Instructions saved. New sessions use them.');
    } else if (f.id === 'rulefile') {
      state.settings = await call('raygent.save_settings', { rule_file: { name: f.dataset.name, text: data.get('text') } });
      toast(`${f.dataset.name} saved. The agent restarted with the new rules.`);
      renderSettings();
    } else if (f.id === 'explain') {
      state.explainCall = data.get('call');
      state.explainOut = (await call('raygent.explain', { call: state.explainCall })).text;
      renderSettings();
    }
  } catch (err) { fail(err); } finally { if (btn) btn.disabled = false; }
});

$notes.addEventListener('click', (e) => { if (e.target.closest('[data-open-setup]')) showStatus(); });
