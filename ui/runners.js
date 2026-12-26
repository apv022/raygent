// Which computer runs tasks, and setting up the model on it.
import { toast } from '/kit/kit.js';
import { runnerLabel } from '/lib.js';
import { PROVIDERS, loadStatus, protocolFields } from '/settings.js';
import { html, raw, render } from '/sol.js';
import { $, info, state } from '/state.js';

// Only the authenticated Settings route sees account status. Never put a
// credential, authorization URL or issuer into the generic action channel.
function planPanel(panel, info) {
  const device = panel.dataset.runnerPlan;
  const name = state.settings.devices.find(d => d.id === device)?.name;
  const current = info.provider === 'chatgpt' ? 'ChatGPT plan' : info.provider === 'api' ? 'API endpoint' : 'Unconfigured';
  const store = { cli: 'CLI config for the same OS user', sol: 'Sol app config', runner: 'runner config' }[info.store];
  const problem = {
    'signed-out': 'No sign-in in this runner’s active configuration. Sign in on the runner as the service user with raygent chatgpt login. Check SOL_APP_DATA/config and the CLI config directory. The official browser callback returns to the signing-in computer’s loopback address.',
    scope: 'This sign-in lacks ChatGPT plan access. Authorize the plan on the runner.',
    unavailable: 'Could not verify this account’s models. Check connectivity and sign-in on the runner.',
    empty: 'This account lists no available plan models.',
    restored: 'Previous Main configuration restored. Refresh to check the plan.',
  }[info.status];
  const choices = info.models || [];
  render(panel, html`
    <p class="why"><strong>Main on ${name}</strong> · ${current} ${info.main} ${['runner','plan'].includes(info.source) ? '· runner override' : ''}</p>
    ${store ? html`<p class="why">Sign-in store · ${store}</p>` : ''}
    ${info.email ? html`<p class="why">ChatGPT account · ${info.email}</p>` : ''}
    ${problem ? html`<p class="why">${problem}</p>` : ''}
    ${info.status === 'ready' && choices.length ? html`
      <label>ChatGPT plan model<select class="select" data-plan-choice>
        ${choices.map(m => html`<option value="${m.slug}" ${info.provider === 'chatgpt' && info.main === m.slug ? raw('selected') : ''}>${m.display_name || m.slug}</option>`)}
      </select></label>
      <p class="why">Changes Main only and restarts the agent on ${name}. Cheap keeps its settings. No API fallback.</p>
      <button type="button" class="save" data-plan-op="use">Use ChatGPT for Main on ${name}</button>` : ''}
    ${info.restore ? html`<button type="button" class="mini" data-plan-op="restore">Restore previous Main on ${name}</button>` : ''}
    <button type="button" class="mini" data-plan-op="status">Refresh plan status</button>
    <p class="why" role="status"></p>`);
  panel.dataset.account = info.account || '';
}

async function runnerPlan(panel, op) {
  const device = panel.dataset.runnerPlan;
  const chooser = $('settings-body').querySelector('[data-host]');
  const status = panel.querySelector('[role=status]');
  if (panel.dataset.busy || !chooser || chooser.disabled) return;
  const selected = () => panel.isConnected && state.settings.host === device &&
    chooser.value === (state.settings.host_auto ? '' : device);
  if (!selected()) { status.textContent = 'Runner changed. Reopen Settings.'; return; }
  const request = { device, op };
  if (op === 'use') {
    request.model = panel.querySelector('[data-plan-choice]').value;
    request.account = panel.dataset.account;
  }
  panel.dataset.busy = '1';
  chooser.disabled = true;
  for (const b of panel.querySelectorAll('button,select')) b.disabled = true;
  status.textContent = op === 'status' ? 'Checking the selected runner…' : 'Updating Main on the runner…';
  try {
    const response = await fetch('/api/runner-plan', {method:'POST', redirect:'error', headers:{
      'Content-Type':'application/json', 'X-Raygent-Settings':'model'}, body:JSON.stringify(request)});
    if (!response.ok) throw new Error();
    const info = await response.json();
    if (!selected() || info.device !== device) throw new Error();
    planPanel(panel, info);
    if (op !== 'status') {
      toast(op === 'use' ? 'Main now uses ChatGPT on this runner.' : 'Previous Main restored.');
      await loadStatus();
    }
  } catch {
    if (panel.isConnected) render(panel, html`
      <p class="why" role="status">Could not confirm the runner’s configuration. Check Sol manager permission, pairing, runner version and account availability.</p>
      <button type="button" class="mini" data-plan-op="status">Refresh plan status</button>`);
  } finally {
    delete panel.dataset.busy;
    chooser.disabled = false;
  }
}

$('settings-body').addEventListener('toggle', e => {
  const panel = e.target.querySelector?.('[data-runner-plan]');
  if (e.target.matches?.('.runner-setup') && e.target.open && panel) runnerPlan(panel, 'status');
}, true);

$('settings-body').addEventListener('click', e => {
  const b = e.target.closest('[data-plan-op]');
  if (b) runnerPlan(b.closest('[data-runner-plan]'), b.dataset.planOp);
});

// Remote keys must never reach the local catalog picker or an action.
function runnerSetup(host) {
  if (host?.state !== 'ready') return '';
  if (!host.configure_model) return html`<p class="why">Update Raygent on ${host.name} to configure its model here.</p>`;
  return html`<details class="runner-setup">
    <summary>Configure model on ${host.name}</summary>
    ${host.configure_plan ? html`<div data-runner-plan="${host.id}">
      <button class="mini" type="button" data-plan-op="status">Check ChatGPT plan</button>
      <p class="why" role="status"></p></div>`
      : html`<p class="why">Update Raygent on ${host.name} for ChatGPT plan controls.</p>`}
    <form method="post" autocomplete="off" data-runner-model="${host.id}">
      <p class="why">Use an OpenAI-compatible endpoint, or https://api.anthropic.com or https://generativelanguage.googleapis.com. The key stays on ${host.name}. Saving restarts its agent.</p>
      <label>Provider<select class="select" data-runner-provider><option value="">Type an endpoint</option>${PROVIDERS.map(([n, u]) => html`<option value="${u}">${n}</option>`)}</select></label>
      <label>Endpoint<input name="base_url" type="url" required placeholder="https://api.openai.com/v1" spellcheck="false" autocapitalize="none"></label>
      <label>Model<input name="model" required placeholder="Exact model name" spellcheck="false" autocapitalize="none"></label>
      ${protocolFields(null, true)}
      <label>Credential<select name="credential" class="select">
        <option value="new">Save a new key</option>
        ${host.model_configured ? html`<option value="reuse">Reuse saved key at this exact endpoint</option>` : ''}
        <option value="none">Endpoint needs no key</option>
      </select></label>
      <label>API key<input name="key" type="password" autocomplete="new-password" placeholder="Enter a new or replacement key" required></label>
      <p class="why">Reuse keeps the runner’s current key, including a linked SolCrypt key if unlocked. ChatGPT sign-in stays separate.</p>
      <div class="row-actions"><button class="save" type="submit">Save on ${host.name}</button></div>
      <p role="status" class="why"></p>
    </form>
  </details>`;
}

export function runnerPanel(st, status) {
  const remote = st.host || st.client_only;
  const devices = st.devices || [];
  const host = devices.find(d => d.id === st.host);
  const name = host?.name || st.host_name || (st.client_only ? 'No runner selected' : 'This device');
  let detail = status.model_configured ? status.model : 'Set up a model below.';
  if (remote) {
    if (!st.sol) detail = 'Connect to Sol to find a computer.';
    else if (!host) detail = st.host ? 'Runner unavailable. Check pairing in Sol.' : status.note || 'Choose a paired computer below.';
    else if (host.state === 'ready') detail = host.model_configured
      ? 'Model configured. Provider credentials stay on the runner.'
      : 'Set up a model on ' + name + ' to start a chat.';
    else detail = runnerLabel(host);
  }
  return html`<section class="sec runner-panel">
    <h2>Run tasks on</h2>
    <div class="runner-current"><strong>${name}</strong>
      ${host?.anchor ? html`<span>Sol Anchor</span>` : ''}
      ${st.host_auto ? html`<span>Automatic</span>` : ''}</div>
    <p class="why" role="status">${detail}</p>
    ${st.sol ? html`<select class="select" data-host aria-label="Run tasks on">
      <option value="" ${(!st.host && !st.local_runner) || st.host_auto ? raw('selected') : ''}>Choose automatically</option>
      ${!st.client_only ? html`<option value="local" ${st.local_runner ? raw('selected') : ''}>This device</option>` : ''}
      ${st.host && !st.host_auto && !host ? html`<option selected disabled value="${st.host}">${name} (unavailable)</option>` : ''}
      ${devices.map(d => html`<option value="${d.id}" data-name="${d.name}" ${d.id === st.host && !st.host_auto ? raw('selected') : ''}>${d.anchor ? 'Anchor · ' : ''}${runnerLabel(d)}</option>`)}
    </select>` : ''}
    ${st.sol ? runnerSetup(host) : ''}
    ${host && !st.host_auto && globalThis.RaygentAndroid?.checkVoiceControl ? html`<button class="mini" type="button" data-check-voice-control>Check phone voice control</button>` : ''}
    ${st.client_only && st.sol && (!st.host || st.host_auto) ? html`<button class="mini" type="button" data-discover>Find runners again</button>` : ''}
  </section>`;
}
