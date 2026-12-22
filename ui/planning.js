import {html, render} from '/sol.js';

// Only the owner page reaches this endpoint. Pin all requests to the runner
// shown when Settings opened and require its current revision for edits.
export function planningPanel(panel, settings) {
  const device = settings.host || '';
  const runner = device ? settings.host_name || device : 'this device';
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  async function request(op, data = {}) {
    panel.setAttribute('aria-busy', 'true');
    for (const b of panel.querySelectorAll('button')) b.disabled = true;
    try {
      const res = await fetch('/api/daily-planning', {method:'POST', redirect:'error', cache:'no-store',
        headers:{'Content-Type':'application/json', 'X-Raygent-Settings':'access'},
        body:JSON.stringify({device, op, ...data})});
      if (!res.ok) throw new Error();
      const s = await res.json();
      if (!panel.isConnected) return;
      const local = t => new Date(t).toLocaleString(undefined, {timeZone:s.Zone, dateStyle:'medium', timeStyle:'short'});
      render(panel, html`<h2>Planning checks</h2>
        <p class="why">Runs on ${runner} while Raygent is open. Reads Sol Tasks and Calendar for one day or seven days starting on the chosen weekday. New Chats can use today's counts alongside remembered goals. Creates no tasks or events.</p>
        ${s.Enabled ? html`<p>Every ${s.Weekday || "day"} at ${s.At} · ${s.Zone}</p>
          <p role="status">Next · ${local(s.Next)}</p>
          ${s.Status !== 'scheduled' ? html`<p>Last · ${local(s.Last)} · ${s.Status}</p>` : ''}
          ${s.Status === 'completed' ? html`<p>${s.Weekday ? "7 days" : "1 day"} · ${s.Counts.Due} due · ${s.Counts.Overdue} overdue · ${s.Counts.Events} calendar occurrences</p>` : ''}
          <p class="why">Sol notice · ${s.Notify ? s.Notice || 'enabled' : 'off'}</p>
          ${s.Retried ? html`<p>Retry · ${s.Status}</p>` : ''}
          ${s.CanRetry ? html`<button type="button" class="mini" data-retry>Retry this check once</button>` : ''}
          <button type="button" class="mini" data-stop-daily>Cancel check</button>`
        : html`<form class="coder-form" autocomplete="off">
          ${s.Status === 'cancelled' ? html`<p role="status">Check cancelled.</p>` : ''}
          <label class="cf-field">Repeat<select name="weekday"><option value="">Every day</option>
            ${['Monday','Tuesday','Wednesday','Thursday','Friday','Saturday','Sunday'].map(day => html`<option value="${day}">Every ${day}</option>`)}
          </select></label>
          <label class="cf-field">Time<input name="at" type="time" required value="08:00"></label>
          <label class="cf-field">Time zone<input name="zone" required maxlength="80" value="${zone}" placeholder="America/Denver"></label>
          <label><input type="checkbox" name="notify"> Send a generic Sol notice using this runner’s task notification settings</label>
          <div><button type="submit" class="mini mini-go">Schedule check</button></div>
        </form>`}
        <button type="button" class="mini" data-refresh-daily>Refresh</button>`);
      const form = panel.querySelector('form');
      if (form) form.onsubmit = e => {
        e.preventDefault();
        e.stopPropagation();
        const input = new FormData(form);
        const weekday = input.get('weekday');
        request(weekday ? 'create-weekly' : 'create', {weekday, revision:s.Revision, at:input.get('at'), zone:input.get('zone').trim(), notify:input.has('notify')});
      };
      const retry = panel.querySelector('[data-retry]');
      if (retry) retry.onclick = () => request('retry', {revision:s.Revision, occurrence:s.Last});
      const cancel = panel.querySelector('[data-stop-daily]');
      if (cancel) cancel.onclick = () => request('cancel', {revision:s.Revision});
    } catch {
      render(panel, html`<h2>Planning checks</h2><p role="alert">Could not confirm the schedule on ${runner}. Check the runner and IANA time zone, then refresh.</p>
        <button type="button" class="mini" data-refresh-daily>Refresh</button>`);
    } finally {
      panel.removeAttribute('aria-busy');
      const refresh = panel.querySelector('[data-refresh-daily]');
      if (refresh) refresh.onclick = () => request('status');
    }
  }
  request('status');
}
