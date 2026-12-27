// Coder: background tasks started from a chat, and the New coding task dialog.
import { place, placeKnown, refreshAccess, startPlace } from '/access.js';
import { keepDraft, renderHead } from '/chat.js';
import { admitSend, autosize } from '/composer.js';
import { recentProjects } from '/context.js';
import { toast } from '/kit/kit.js';
import { runnerLabel } from '/lib.js';
import { hideMenu } from '/menus.js';
import { loadSettings } from '/settings.js';
import { closeDrawer, startNew } from '/sidebar.js';
import { call, html, raw, render } from '/sol.js';
import { $, $text, fail, startingCoders, state } from '/state.js';
import { turns } from '/timeline.js';
import { dictating } from '/voice.js';

// ---------- the Coder handoff ----------
// Owner-only handoff. A model reply supplies editable plain text only.
export function linkedCoder(id) {
  return id && state.sessions.find(s => s.chat_parent === id && s.mode === 'coder');
}

export function coderProposal() {
  for (let i = state.tl.items.length - 1; i >= 0; i--) {
    const item = state.tl.items[i];
    if (item.kind === 'user') break;
    if (item.kind !== 'tool' || item.call.tool !== 'coder_task' || item.status !== 'ok') continue;
    try {
      const q = JSON.parse(item.call.arguments);
      if (q.action === 'propose' && typeof q.name === 'string' && typeof q.brief === 'string') return q;
    } catch { /* redaction may leave an unreadable draft */ }
  }
  return null;
}

let dispatch;
export async function reviewCoder(chat) {
  if (!state.settings) await loadSettings(false);
  if (!state.settings || chat !== state.cur) return;
  const device = state.settings.host || '';
  if (state.settings.client_only && !device) return fail(new Error('Select a runner in Settings.'));
  const reply = turns(state.tl.items).at(-1)?.parts.filter(p => p.kind === 'assistant').map(p => p.text).join('\n').trim() || '';
  const [name, ...lines] = reply.split('\n');
  dispatch = {chat, device};
  $('dispatch-runner').textContent = 'Chat runner · ' + (device ? (state.settings.host_name || device) : 'This device');
  const proposal = coderProposal();
  $('dispatch-name').value = proposal?.name || name.slice(0, 120);
  $('dispatch-brief').value = proposal?.brief || (lines.join('\n').trim() || reply).slice(0, 7000);
  $('dispatch-project').value = '';
  resetDispatch();
  $('dispatch-dialog').show();
}

function resetDispatch() {
  dispatch.checked = null;
  $('dispatch-review').textContent = '';
  $('dispatch-error').hidden = true;
  $('dispatch-submit').textContent = 'Check project';
}

$('dispatch-close').onclick = () => $('dispatch-dialog').close();
$('dispatch-form').oninput = resetDispatch;
$('dispatch-form').onsubmit = async e => {
  e.preventDefault();
  const d = dispatch, button = $('dispatch-submit');
  if (!d || button.disabled) return;
  const path = $('dispatch-project').value.trim();
  const name = $('dispatch-name').value.trim(), brief = $('dispatch-brief').value.trim();
  button.disabled = true;
  $('dispatch-error').hidden = true;
  try {
    if (!name || !brief || !path) throw new Error('Enter a project, name and instructions.');
    if (state.cur !== d.chat || d.device !== (state.settings?.host || '')) throw new Error('Runner or Chat changed. Reopen this dialog.');
    if (!d.checked) {
      const checked = await folderRequest({device:d.device, path});
      if (d !== dispatch || path !== $('dispatch-project').value.trim()) return;
      if (!checked.path || checked.missing || !checked.identity || !['none','pasta'].includes(checked.network))
        throw new Error('Choose an existing project on an updated runner.');
      d.checked = checked;
      $('dispatch-review').textContent = checked.path + ' mounts read/write at /work in a dedicated container. ' +
        (checked.network === 'pasta' ? 'Internet enabled. Code can send data.' : 'Offline.');
      button.textContent = 'Approve and start';
      return;
    }
    const {identity, network, path:project} = d.checked;
    const task = {chat:d.chat, device:d.device, identity, network, project, name, brief, approved:true};
    startingCoders.add(d.chat);
    $('dispatch-dialog').close();
    renderHead();
    const out = await admitSend('coder.' + d.chat, JSON.stringify(task),
      request_id => folderRequest({...task, zone: clientZone(), request_id}, '/api/chat-coder'));
    startingCoders.delete(d.chat);
    if (d.chat === state.cur && !linkedCoder(d.chat)) {
      render($('coder-bar'), html`<span role="status">Coder · ${out.status} · ${out.session}</span>`);
      $('coder-bar').hidden = false;
    }
  } catch (err) {
    if (startingCoders.delete(d.chat)) {
      renderHead();
      fail(new Error('Coder start unconfirmed. Check history before retrying. ' + err.message));
      return;
    }
    if (dispatch !== d) return;
    resetDispatch();
    $('dispatch-error').textContent = err.message;
    $('dispatch-error').hidden = false;
  } finally { button.disabled = false; }
};

// New coding task and Continue in Coder open the same dialog: it says what carries over (for a
// chat, its title and last exchange as text; nothing else), asks for the device and folder,
// and calls raygent.coder_prepare, which starts nothing. Then a separate, empty Coder task
// opens with that first message in the composer; it runs only when you send it. A chosen
// device that can't be reached is an error here, never a quiet switch to this device.

// at names the location only for Host: an older runner knows containers alone.
const at = (location) => (location === 'host' ? { location } : {});
const cfWhere = () => $('coder-form').elements['cf-location'].value;

const coderDlg = { from: null, draft: '' };
export async function openCoderDialog({ from = null }) {
  dictating.discard();
  hideMenu();
  closeDrawer(false);
  coderDlg.from = from;
  coderDlg.draft = from ? '' : $text.value.trim();
  const fromInfo = from && state.sessions.find((x) => x.id === from);
  $('coder-dialog').querySelector('h2').textContent = from ? 'Continue in Coder' : 'New coding task';
  $('cf-carry').textContent = from
    ? `The title of “${fromInfo?.title || 'this chat'}” and its last exchange go into your first message as text, which you can edit before sending. No files, artifacts or permissions carry over.`
    : coderDlg.draft ? 'Your draft goes into the first message; you can edit it before sending.' : '';
  $('cf-carry').hidden = !$('cf-carry').textContent;
  const pre = $('cf-preview');
  pre.hidden = true;
  $('cf-error').hidden = true;
  $('cf-open').disabled = false;
  $('coder-dialog').show();
  if (!state.settings) await loadSettings(false);
  await placeKnown().catch(() => {}); // another device can still be picked
  const st = state.settings || {};
  render($('cf-device'), html`<option value="">${st.client_only ? 'Choose automatically' : 'This device'}${!st.client_only && state.status?.node ? ` (${state.status.node})` : ''}</option>
    ${(st.devices || []).map((d) => html`<option value="${d.id}" ${d.id === st.host ? raw('selected') : ''}>${runnerLabel(d)}</option>`)}`);
  $('cf-device').value = st.host || '';
  $('cf-folder').value = '';
  $('coder-form').elements['cf-location'].value = place()?.location || 'podman'; // an older runner knows only containers
  coderFields();
  if (from) {
    try {
      const out = await call('raygent.coder_prepare', { session: from }, { dryRun: true });
      pre.textContent = out.draft;
      pre.hidden = !out.draft;
    } catch { /* the preview is shown when the task opens */ }
  }
}

let folderSeq = 0;
let missingFolder;
function clearMissingFolder() {
  missingFolder = null;
  $('cf-create-path').hidden = true;
}

function offerMissingFolder(checked, device, entered) {
  missingFolder = { checked, device, entered };
  $('cf-error').textContent = 'Directory does not exist on this runner: ' + checked.path;
  $('cf-error').hidden = false;
  $('cf-create-path').hidden = false;
  $('cf-create-path').focus();
}

$('cf-folder').addEventListener('input', () => {
  ++folderSeq;
  clearMissingFolder();
  $('cf-error').hidden = true;
  $('cf-open').disabled = false;
});

$('cf-create-path').addEventListener('click', async () => {
  const todo = missingFolder, seq = ++folderSeq;
  if (!todo || todo.device !== $('cf-device').value || todo.entered !== $('cf-folder').value.trim()) return;
  $('cf-create-path').disabled = true;
  $('cf-open').disabled = true;
  try {
    const out = await folderRequest({device: todo.device, path: todo.checked.path, create: true, identity: todo.checked.identity, ...at(cfWhere())});
    if (seq !== folderSeq) return;
    if (out.missing || out.path !== todo.checked.path) throw new Error('The runner did not confirm the folder was created.');
    $('cf-folder').value = out.path;
    clearMissingFolder();
    $('cf-error').hidden = true;
    $('cf-open').focus();
  } catch (err) {
    if (seq === folderSeq) {
      clearMissingFolder();
      $('cf-error').textContent = err.message;
      $('cf-error').hidden = false;
    }
  } finally {
    $('cf-create-path').disabled = false;
    if (seq === folderSeq) $('cf-open').disabled = false;
  }
});

function closeNewFolder() {
  ++folderSeq;
  clearMissingFolder();
  $('cf-new').setAttribute('aria-expanded', 'false');
  $('cf-create').hidden = true;
  $('cf-folder').disabled = $('cf-device').disabled = $('cf-new').disabled = $('cf-open').disabled = false;
  $('cf-parent').replaceChildren();
  $('cf-name').value = '';
  $('cf-error').hidden = true;
}

export function clientZone() { return Intl.DateTimeFormat().resolvedOptions().timeZone; }
async function folderRequest(data, path = '/api/project-folder') {
  const res = await fetch(path, { method: 'POST', redirect: 'error', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(data) });
  if (!res.ok) throw new Error((await res.text()).trim() || 'Runner unavailable');
  return res.json();
}

function folderPath() {
  const name = $('cf-name').value, parent = $('cf-parent').value;
  const valid = parent && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(name);
  $('cf-path').textContent = valid ? 'Create ' + parent + '/' + name + ' on ' + $('cf-device').selectedOptions[0].textContent
    : 'Use one name starting with a letter or number. Dots, underscores and hyphens are allowed.';
  $('cf-mkdir').disabled = !valid;
}

$('cf-name').addEventListener('input', folderPath);
$('cf-name').addEventListener('keydown', e => { if (e.key === 'Enter') e.preventDefault(); });
$('cf-parent').addEventListener('change', folderPath);
$('cf-new').addEventListener('click', async () => {
  if (!$('cf-create').hidden) { closeNewFolder(); return; }
  const device = $('cf-device').value, seq = ++folderSeq;
  $('cf-error').hidden = true;
  $('cf-new').disabled = true;
  try {
    if (!device && state.settings?.client_only) throw new Error('Select a runner first.');
    const result = await folderRequest({device});
    if (seq !== folderSeq) return;
    if (!result.parents?.length) throw new Error('No available project parents on this runner. Choose an existing folder.');
    for (const p of result.parents) {
      const opt = new Option(p.path, p.path);
      opt.dataset.identity = p.identity;
      $('cf-parent').append(opt);
    }
    $('cf-create').hidden = false;
    $('cf-new').setAttribute('aria-expanded', 'true');
    $('cf-open').disabled = true;
    folderPath();
    $('cf-name').focus();
  } catch (err) {
    if (seq === folderSeq) { $('cf-error').textContent = err.message; $('cf-error').hidden = false; }
  } finally { if (seq === folderSeq) $('cf-new').disabled = false; }
});

$('cf-mkdir').addEventListener('click', async () => {
  const device = $('cf-device').value, seq = ++folderSeq;
  const parent = $('cf-parent').value, identity = $('cf-parent').selectedOptions[0].dataset.identity;
  const name = $('cf-name').value;
  $('cf-error').hidden = true;
  const controls = ['cf-new','cf-device','cf-folder','cf-mkdir','cf-parent','cf-name'];
  for (const id of controls) $(id).disabled = true;
  try {
    const out = await folderRequest({device,parent,identity,name});
    if (seq !== folderSeq || device !== $('cf-device').value || out.path !== parent + '/' + name) return;
    $('cf-folder').value = out.path;
    closeNewFolder();
    $('cf-open').focus();
  } catch (err) {
    if (seq === folderSeq) { $('cf-error').textContent = err.message; $('cf-error').hidden = false; }
  } finally { for (const id of controls) $(id).disabled = false; }
});

function coderFields() {
  closeNewFolder();
  const label = $('cf-device').selectedOptions[0]?.textContent || 'selected runner';
  $('cf-note').textContent = label + (cfWhere() === 'host' ? ' · Host. It starts in this folder, as your own user there.' : ' · Podman. It sees only this folder, with internet on.') + ' Nothing runs until you send.';
  const list = $('cf-device').value === (state.settings?.host || '') ? recentProjects() : [];
  render($('cf-recent'), html`${list.slice(0, 4).map((s) => html`<button type="button" class="mini" data-cf-recent="${s.project}" title="${s.project}">${s.project.replace(/\/+$/, '').split('/').pop()}</button>`)}`);
}

$('cf-recent').addEventListener('click', (e) => {
  const b = e.target.closest('[data-cf-recent]');
  if (!b) return;
  $('cf-folder').value = b.dataset.cfRecent;
  $('cf-folder').dispatchEvent(new Event('input'));
  $('cf-open').focus();
});
for (const r of $('coder-form').elements['cf-location']) r.addEventListener('change', coderFields);
$('cf-device').addEventListener('change', () => { $('cf-folder').value = ''; coderFields(); });
export function newTask(prompt) {
  const mode = state.libChat ? 'chat' : state.mode;
  if (mode !== 'coder') return { prompt, mode, ...startPlace() };
  const p = state.coderProject;
  if (!p?.path || p.device !== (state.settings?.host || '')) throw new Error('Choose a project on the current runner in New coding task.');
  return { prompt, mode, project: p.path, project_device: p.device, ...startPlace() };
}

$('cf-cancel').addEventListener('click', () => $('coder-dialog').close());
$('coder-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!$('cf-create').hidden) return;
  const st = state.settings || {}, device = $('cf-device').value;
  const args = { device };
  const project = { path: $('cf-folder').value.trim(), device, location: cfWhere() };
  if (!project.path || (st.client_only && !device)) {
    $('cf-error').hidden = false;
    $('cf-error').textContent = 'Select a runner and enter a project directory.';
    return;
  }
  if (coderDlg.from) args.session = coderDlg.from;
  if (coderDlg.draft) args.draft = coderDlg.draft;
  const seq = ++folderSeq;
  clearMissingFolder();
  $('cf-open').disabled = true;
  $('cf-error').hidden = true;
  try {
    let checked, legacy = false;
    try {
      checked = await folderRequest({device, path: project.path, ...at(project.location)});
      // Earlier runners ignored the new request field and returned project parents.
      legacy = !checked.path && !checked.missing && ['none', 'pasta'].includes(checked.network);
      if (project.location === 'host' && (legacy || checked.network)) throw new Error('Update Raygent on that device to work on its Host, or choose Podman.');
    } catch (err) {
      // Fall back only when the runner explicitly lacks this endpoint, never on
      // authorization, invalid path, or transport errors.
      if (err.message !== 'runner does not support new folders' &&
          err.message !== 'Update the selected runner to create a project folder.') throw err;
      legacy = true;
    }
    if (seq !== folderSeq || !$('coder-dialog').querySelector('dialog').open) return;
    if (!legacy && (!checked?.path || (checked.missing && !checked.identity))) {
      throw new Error('The runner did not confirm that project directory.');
    }
    if (checked?.missing) {
      offerMissingFolder(checked, device, project.path);
      return;
    }
    if (!legacy) project.path = checked.path;
    const out = await call('raygent.coder_prepare', args);
    if (seq !== folderSeq || !$('coder-dialog').querySelector('dialog').open) return;
    $('coder-dialog').close();
    if (out.changed.includes('host')) {
      // The agent this page talks to changed: reload, then open the task from here.
      sessionStorage.setItem('raygent.coderDraft', JSON.stringify({ draft: out.draft, project, legacy }));
      location.hash = '';
      location.reload();
      return;
    }
    await loadSettings(false);
    enterCoder(out.draft, out, project, legacy);
  } catch (err) {
    if (seq !== folderSeq) return;
    $('cf-error').textContent = err?.message || String(err);
    $('cf-error').hidden = false;
    if (device !== (st.host || '')) loadSettings(false);
  } finally {
    if (seq === folderSeq) $('cf-open').disabled = false;
  }
});

export function enterCoder(draft, out, project, legacy = false) {
  startNew('coder');
  state.coderProject = project;
  if (project.location) state.draftPlace = { ...state.draftPlace, location: project.location };
  refreshAccess();
  $text.value = draft || '';
  autosize();
  keepDraft();
  renderHead();
  $text.focus();
  if (legacy) toast('Update the selected runner to check or create typed folders. Nothing runs until you send.');
}

/** useProject starts a new Coder task in a folder that was used before, keeping what is typed. */
export async function useProject(path, draft = '') {
  const device = state.settings?.host || '';
  try {
    const location = place()?.location;
    const checked = await folderRequest({ device, path, ...at(location) });
    if (checked.missing) throw new Error(`${path} is no longer there.`);
    enterCoder(draft, null, { path: checked.path || path, device, location });
  } catch (err) { fail(err); }
}
