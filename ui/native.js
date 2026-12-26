// Codex and Claude Code sessions on a paired computer.
import { loadSettings } from '/settings.js';
import { call, html, render } from '/sol.js';
import { $, state } from '/state.js';

// A watch is read-only. Closing the sheet detaches from the host without ending the job.
{
  const field = (id) => $('native-' + id);
  let stream, selected = '', busy = false;
  const disable = () => { field('start').disabled = field('stop').disabled = true; };
  function watch(id = '') {
    stream?.close();
    disable();
    selected = id;
    field('output').textContent = '';
    field('list').replaceChildren();
    const host = field('host').value;
    field('project').disabled = field('runner').disabled = !!id;
    field('start').textContent = id ? 'Resume' : 'Start';
    field('status').textContent = host ? 'Connecting…' : 'Choose the host that owns the project.';
    if (!host) return;
    const es = stream = new EventSource('/api/coding?' + new URLSearchParams({host, id}));
    es.onmessage = (event) => {
      if (es !== stream) return;
      const v = JSON.parse(event.data), j = v.Detail;
      const active = ['active', 'blocked', 'stopping'].includes(j?.State);
      field('start').disabled = busy || !!id && (!j?.Native || active || j.State === 'interrupted');
      field('stop').disabled = busy || !active || j.State === 'stopping';
      field('status').textContent = field('host').selectedOptions[0].text + ' · ' + (j ? j.State + ' · ' + (j.Native || j.ID) : v.Jobs.length + ' sessions');
      render(field('list'), html`${v.Jobs.map((x) => html`<button type="button" class="mini" data-job="${x.ID}" aria-pressed="${id === x.ID}">${x.Project} · ${x.Runner} · ${x.State} · ${x.ID.slice(0, 8)}</button>`)}`);
      if (j) {
        field('project').value = j.Project;
        field('runner').value = j.Runner;
        field('output').textContent = j.Output;
      }
    };
    es.onerror = () => { if (es === stream) { disable(); field('status').textContent = 'Host offline or unavailable. Reconnecting without running anything.'; } };
    es.addEventListener('offline', es.onerror);
  }
  field('open').onclick = async () => {
    await loadSettings(false);
    const st = state.settings;
    if (!st) return;
    render(field('host'), html`<option value="">Choose a host</option>${!st.client_only ? html`<option value="local">This computer</option>` : ''}${(st.devices || []).map((d) => html`<option value="${d.id}">${d.name || d.id}${d.online ? '' : ' (offline)'}</option>`)}`);
    field('panel').show(); watch();
  };
  field('host').onchange = () => { field('prompt').value = field('project').value = ''; watch(); };
  field('new').onclick = () => { field('prompt').value = field('project').value = ''; watch(); };
  field('list').onclick = (e) => { const b = e.target.closest('[data-job]'); if (b) { field('prompt').value = ''; watch(b.dataset.job); } };
  field('panel').addEventListener('close', () => { stream?.close(); stream = null; });
  async function control(op) {
    if (busy || !field('host').value) return;
    const old = stream;
    const args = {op, host:field('host').value, id:selected};
    if (op !== 'stop') {
      if (!confirm(op + ' ' + field('runner').value + ' on ' + field('host').selectedOptions[0].text + ' in ' + field('project').value + '? This uses native quota.')) return;
      Object.assign(args, {prompt:field('prompt').value, project:field('project').value, runner:field('runner').value,
        token:Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2,'0')).join('')});
    }
    busy = true; disable();
    try {
      const out = await call('raygent.coding', args);
      if (old === stream) { field('prompt').value = ''; watch(out.Detail.ID); }
    } catch (e) {
      if (old === stream) field('status').textContent = (e.message || 'Request unconfirmed') + ' · Reopen and check the session list before retrying.';
    } finally { busy = false; }
  }
  field('form').onsubmit = (e) => { e.preventDefault(); if (!field('start').disabled) control(selected ? 'resume' : 'start'); };
  field('stop').onclick = () => control('stop');
}
