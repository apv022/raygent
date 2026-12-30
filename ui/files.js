import { localPicture, windowPicture, postPicture } from '/picture.js';
// Files attached to a message, and the composer's + menu.
import { renderHead } from '/chat.js';
import { toast } from '/kit/kit.js';
import { fileBlock, fileSize } from '/lib.js';
import { $menu, hideMenu, menuAnchor, popMenu } from '/menus.js';
import { call, html, render } from '/sol.js';
import { $, info, state } from '/state.js';

// ---------- attachments: text files go into the message ----------

state.files = [];
export const bytes = (t) => new TextEncoder().encode(t).length;
// Where attached files go, said before sending: into the message, as text, to the model on the
// device that runs the session.
export const picture = () => state.files.find(f => f.image);
function filesWhere() {
  if (picture()) return 'Send shares this preview with the local Chat runner’s model for this turn. Read text uses Tesseract on this device and replaces the picture with text.';
  const s = state.status || {}, st = state.settings, i = info();
  const device = i?.owner || (st?.host ? st.host_name || 'your other device' : s.node || 'this device');
  return `They go into your message as text, to the model on ${device}.`;
}

export function renderFiles() {
  render($('files'), html`${state.files.map((f, i) => f.image ? html`<span class="file-pill picture">
      <img src="${f.image}" alt="Picture preview"><button type="button" data-read>Read text</button>
      <button type="button" data-unattach="${i}" aria-label="Remove picture">×</button></span>` : html`<span class="file-pill" title="${f.name}, ${fileSize(bytes(f.text))} of text">
      <sol-icon name="file"></sol-icon><span>${f.name}</span><span class="file-size">${fileSize(bytes(f.text))}</span>
      <button type="button" data-unattach="${i}" aria-label="Remove ${f.name}">×</button></span>`)}
    ${state.files.length ? html`<span class="files-where why">${filesWhere()}</span>` : ''}`);
}

// Chat capabilities are reported by the execution device. They are not
// per-conversation switches and never change Sol or platform approvals.
export async function loadGrants() {
  try { state.grantInfo = (await call('raygent.grants', {})).grants || []; } catch { state.grantInfo = []; }
}

export function chatToolsPanel() {
  const list = state.grantInfo || [];
  return html`<section class="sec"><h2>Chat tools</h2>
    <p class="why">The access level of this chat decides what asks. Sol permissions still apply.</p>
    ${list.length ? list.map(g => html`<p class="why" data-capability="${g.name}"><strong>${g.label}</strong> · ${g.available ? g.detail || 'Available' : g.reason || 'Unavailable on this runner'}</p>`)
      : html`<p class="why">Check the runner connection and model setup to see available tools.</p>`}
  </section>`;
}

// The composer's +: the secondary actions, in one menu.
$('plus').addEventListener('click', (e) => {
  e.stopPropagation();
  if (!$menu.hidden && menuAnchor === $('plus')) { hideMenu(); return; }
  popMenu($('plus'), [
    { act: 'drive', icon: 'folder', label: 'Browse SolDrive privately' },
    { act: 'attach', icon: 'file', label: 'Attach a file or picture…' },
    { act: 'window', icon: 'device', label: 'Attach one window screenshot…' },
    { act: 'use-art', icon: 'grid', label: state.arts.length ? 'Use an artifact…' : 'Use an artifact (none in this chat)', disabled: !state.arts.length },
    { act: 'new-coder', icon: 'folder-plus', label: 'New coding task…' },
    { act: 'native', icon: 'device', label: 'Codex and Claude Code…' },
  ], null, { above: true });
});

async function attachPicture(destination, read) {
  try {
    const image = await read();
    if (destination !== state.files) throw new Error('Chat changed. Select the picture again.');
    if (picture()) throw new Error('Remove the current picture first.');
    destination.push({ image, name: 'Picture' });
    renderFiles();
    renderHead();
  } catch (e) { toast(e.name === 'NotAllowedError' ? 'Window sharing canceled or denied.' : e.message, { kind: 'error' }); }
}
$('file-in').addEventListener('window-shot', () => attachPicture(state.files, windowPicture));

$('file-in').addEventListener('change', async (e) => {
  const destination = state.files;
  for (const f of e.target.files) {
    if (f.type?.startsWith('image/') || /\.(png|webp|jpe?g|gif|svg|heic)$/i.test(f.name)) {
      await attachPicture(destination, () => localPicture(f));
      continue;
    }
    if (f.size > 512 * 1024) { toast(`${f.name} is over 512 KB; put it in the working folder instead`, { kind: 'error' }); continue; }
    const text = await f.text();
    if (text.includes('\u0000')) { toast(`${f.name} looks binary; only text files can be attached`, { kind: 'error' }); continue; }
    destination.push({ name: f.name, text });
  }
  e.target.value = '';
  renderFiles();
  renderHead();
});

$('files').addEventListener('click', async (e) => {
  if (e.target.closest('[data-read]')) {
    const file = picture();
    if (state.sending || !file) return;
    try {
      const { text } = await postPicture({ ocr: true, picture: file.image });
      if (file !== picture() || !text) return;
      state.files.splice(state.files.indexOf(file), 1, { name: 'Window text.txt', text });
      renderFiles();
    } catch (err) { toast(err.message, { kind: 'error' }); }
    return;
  }
  const b = e.target.closest('[data-unattach]');
  if (b) { state.files.splice(+b.dataset.unattach, 1); renderFiles(); renderHead(); }
});

export function withFiles(text) {
  if (!state.files.length) return text;
  const parts = state.files.filter(f => !f.image).map((f) => fileBlock(f.name, f.text));
  if (!parts.length) return text;
  return parts.join('\n\n') + '\n\n' + text;
}
