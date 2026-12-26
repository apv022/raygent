// Schedules and hooks.
import { html, render } from '/sol.js';
import { state } from '/state.js';

export function schedulesPanel(panel, st) {
  const Session = state.libChat ? '' : state.cur;
  const Device = st.host || '';
  const target = state.sessions.find(s => s.id === Session && !s.archived && !s.chat_parent);
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  let rows = [], busy = false;
  function show(edit = {}) {
    render(panel, html`<h2>Schedules &amp; hooks</h2>
      <p class="why">${st.host_name || 'This runner'} · Open a chat or dedicated Coder task to add a schedule. Jobs saved here start disabled. In chat, ask for a reminder or completion hook and approve it there. Enabling permits metered model calls with that conversation’s history. Runs can use this conversation’s tools and shell unattended under its current permissions. Tool results may reach the model provider. Normal approvals and denials apply.</p>
      <button class="mini" data-job="list">Refresh status</button>
      ${rows.map(j => html`<article>
        <h3>${state.sessions.find(s => s.id === j.Session)?.title || j.Session}</h3>
        <p>${j.Enabled ? 'Enabled' : 'Disabled'} · ${j.Conditional ? 'Check until met · ' : ''}${j.Kind || j.When} · ${j.Zone} · ${j.Model}</p>
        <p class="why">${j.Project || 'Chat'} · ${j.Node} · ID <code>${j.ID}</code></p>
        <p>${j.Prompt}</p>
        <p class="why">${j.Cap ? j.Starts+'/'+j.Cap+' total starts · ' : ''}${j.Used}/${j.Limit} starts per UTC day ${j.Enabled && Date.parse(j.Next)>0 ? '· Next ' + new Date(j.Next).toLocaleString([], {timeZone:j.Zone}) : ''}</p>
        <details><summary>${j.History[0]}</summary>${j.History.slice(1).map(h => html`<p>${h}</p>`)}</details>
        ${j.Enabled ? html`<button class="mini" data-id="${j.ID}" data-job="pause">Pause</button>
          <button class="mini" data-id="${j.ID}" data-job="cancel">Cancel run</button>`
          : html`${j.Cap && j.Starts >= j.Cap ? 'Run limit reached' : html`<button class="mini" data-id="${j.ID}" data-job="enable">Enable paid or local runs</button>`}
          <button class="mini" data-id="${j.ID}" data-job="edit">Edit</button>
          <button class="mini" data-id="${j.ID}" data-job="remove">Delete</button>`}
      </article>`)}
      ${target || edit.ID ? html`<form data-job-form>
        <h3>${edit.ID ? 'Edit' : 'New'} · ${edit.Session || target.title || Session}</h3>
        <label>Fixed owner instructions<textarea name="Prompt" required maxlength="4096" rows="3">${edit.Prompt || ''}</textarea></label>
        <label>Time zone<input name="Zone" required value="${edit.Zone || zone}"></label>
        <label>Schedule · leave empty for a hook<input name="When" placeholder="0 7 * * * or 6h or RFC3339" value="${edit.When || ''}"></label>
        <label>Hook · exact event name<input name="Kind" placeholder="pass_complete" value="${edit.Kind || ''}"></label>
        <label>Maximum starts per UTC day<input name="Limit" type="number" min="1" max="24" required value="${edit.Limit || 1}"></label>
        <button class="mini mini-go" type="submit">Save disabled</button>
      </form>` : ''}
      <p role="status" class="why"></p>`);
    const form = panel.querySelector('form');
    if (form) form.onsubmit = e => {
      e.preventDefault();
      const fields = Object.fromEntries(new FormData(form));
      change({ ...fields, Limit:Number(fields.Limit), Session:edit.Session || Session, ID:edit.ID, Revision:edit.Revision, Op:edit.ID?'edit':'create' });
    };
  }
  async function change(q) {
    if (busy || !panel.isConnected) return;
    busy = true;
    try {
      const res = await fetch('/api/schedules', {method:'POST',headers:{'Content-Type':'application/json','X-Raygent-Settings':'access'},body:JSON.stringify({...q, Device})});
      if (!res.ok) throw Error();
      rows = (await res.json()).Jobs || [];
      show();
    } catch {
      panel.querySelector('[role=status]').textContent='Schedules unavailable or changed. Check the selected runner, permission and time zone. Choose either an event or a time.';
    } finally { busy=false; }
  }
  panel.onclick = e => {
    const b = e.target.closest('[data-job]');
    if (!b || busy) return;
    const Op=b.dataset.job, ID=b.dataset.id, row=rows.find(j=>j.ID===ID);
    if (Op==='edit') return show(row);
    if (Op==='remove' && !confirm('Delete this disabled schedule and its event history?')) return;
    change({Op,ID,Revision:row?.Revision, SessionTools:Op==='enable'});
  };
  show();
  change({Op:'list'});
}
