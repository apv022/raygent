// A private look into SolDrive. What it shows never reaches the chat or a model.
import { call } from '/sol.js';
import { $ } from '/state.js';

// Private selections originate only in this owner's composer or picker.
// No model, transcript, artifact, browser storage or HTML rendering of file text.
let selectionAbort, selectionRunner;
export const picker = $('drive-picker');
function clearSelection() {
  selectionAbort?.abort();
  $('drive-path').value = '';
  $('drive-runner').textContent = '';
  $('drive-results').replaceChildren();
  $('drive-status').textContent = '';
}
picker.addEventListener('close', clearSelection);
window.addEventListener('pagehide', () => { clearSelection(); picker.close(); });
export async function openDrive(folder = '', name = '', op = 'list') {
  clearSelection();
  selectionRunner = undefined;
  picker.show();
  $('drive-status').textContent = 'Checking runner…';
  const controller = selectionAbort = new AbortController();
  let st;
  try { st = await call('raygent.settings', {}); } catch {}
  if (controller.signal.aborted) return;
  if (!st || (!st.host && st.client_only)) {
    $('drive-status').textContent = 'Select a connected runner in Settings.';
    return;
  }
  selectionRunner = st.host || '';
  $('drive-runner').textContent = (st.host_name || 'This device') + ' · Private preview. File text stays out of Chat history and model requests.';
  browseDrive(folder, name, op);
}

async function browseDrive(folder, name = '', op = 'list', offset = 0) {
  selectionAbort?.abort();
  const controller = selectionAbort = new AbortController();
  const status = $('drive-status'), results = $('drive-results');
  const go = (label, run) => {
    const b = document.createElement('button');
    b.type = 'button'; b.className = 'mini'; b.textContent = label;
    b.addEventListener('click', run); results.append(b);
  };
  results.replaceChildren();
  $('drive-path').value = folder;
  status.textContent = op === 'count' ? 'Counting in an isolated offline container…' : 'Opening selection…';
  try {
    const res = await fetch('/api/drive-selection', {method:'POST', redirect:'error', cache:'no-store',
      signal:controller.signal, headers:{'Content-Type':'application/json','X-Raygent-Drive':'selection'},
      body:JSON.stringify({device:selectionRunner, folder, name, op, offset})});
    if (!res.ok) throw Error();
    const r = await res.json();
    if (controller.signal.aborted) return;
    if (r.problem) { status.textContent = r.problem; return; }
    if (name) {
      status.textContent = name + (op === 'count' ? ' · Offline container' : ' · Local text');
      go('Back to folder', () => browseDrive(folder));
      if (op !== 'read') go('Read text', () => browseDrive(folder,name,'read'));
      if (op !== 'summary') go('Opening points', () => browseDrive(folder,name,'summary'));
      if (op !== 'count') go('Count offline', () => browseDrive(folder,name,'count'));
      const pre = document.createElement('pre');
      pre.textContent = r.text || 'Empty file'; results.append(pre);
      return;
    }
    status.textContent = r.entries?.length ? 'Select a folder or text file (up to 64 KiB).' : 'No visible entries.';
    if (folder) go('↑ Parent folder', () => browseDrive(folder.split('/').slice(0,-1).join('/')));
    if (offset) go('First page', () => browseDrive(folder));
    for (const entry of r.entries || []) {
      const dir = entry.type === 'dir';
      go(entry.name + (dir ? ' /' : ' · ' + entry.size + ' B'), () => dir
        ? browseDrive([folder,entry.name].filter(Boolean).join('/'))
        : browseDrive(folder,entry.name,'read'));
    }
    if (r.next) go('Next page', () => browseDrive(folder,'','list',r.next));
  } catch {
    if (!controller.signal.aborted) status.textContent = 'Check Sol and update Raygent on the selected runner.';
  }
}

$('drive-form').addEventListener('submit', e => {
  e.preventDefault();
  if (selectionRunner !== undefined) browseDrive($('drive-path').value.trim().replace(/^SolDrive\//i,'').replace(/\/$/,''));
});

export function drivePrompt(text) {
  const match = /^(what['’]s in|what is in|list|read|summari[sz]e)\s+(?:my\s+)?SolDrive(?:\/(.*?))?\??$/i.exec(text);
  if (!match) return false;
  const parts = (match[2] || '').replace(/\/$/,'').split('/');
  const file = /^(read|summari)/i.test(match[1]) ? parts.pop() : '';
  openDrive(parts.join('/'), file, !file ? 'list' : /^read/i.test(match[1]) ? 'read' : 'summary');
  return true;
}
