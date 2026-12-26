// The model picker, for a chat and for the settings forms.
import { renderHead } from '/chat.js';
import { toast } from '/kit/kit.js';
import { pickerOptions } from '/lib.js';
import { showMenu } from '/menus.js';
import { cats, formModel, openSettings, refreshCatalog, setFormModel, setManual } from '/settings.js';
import { call, html, render } from '/sol.js';
import { $, $text, $who, fail, info, state } from '/state.js';

// ---------- the model dropdown ----------
// One searchable list for two places: the context bar's chip switches this chat's model (or, in a
// new chat, the one it will start with); a settings picker fills its form's model field for the endpoint that
// form has selected (nothing is saved until Save). Keys: type to filter, Up/Down, Enter, Escape.

export const $mm = $('model-menu');
export const models = { list: null, current: '', error: '', sel: 0, picker: null }; // picker: null for the chat chip, else { role, form, anchor } of a settings form
async function openModelMenu() {
  const session = state.cur;
  if (state.libChat) { openSettings('models'); return; }
  models.picker = null;
  Object.assign(models, { session, sel: 0, list: null, error: '', current: '', effort: '', efforts: [] });
  placeModelMenu($('model-chip'), false);
  $('model-filter').value = '';
  $('model-filter').focus();
  renderModels();
  try {
    const out = session ? await call('raygent.chat_control', { session, op: 'model' }) : await call('raygent.models', {});
    if (models.session !== session) return;
    // A new chat has no session yet: the choice is kept and goes with the first message.
    if (!session) { out.notice = out.error || ''; out.current = state.draftModel || out.current; }
    Object.assign(models, { list: out.models || [], current: out.current, error: out.notice || '', effort: out.effort || '', efforts: out.efforts || [] });
  } catch (e) {
    if (models.session !== session) return;
    models.error = e.message; models.list = [];
  }
  if (models.picker || $mm.hidden || state.cur !== session) return;
  renderModels();
  placeModelMenu($('model-chip'), false);
}

export function placeModelMenu(anchor, above) {
  const r = anchor.getBoundingClientRect();
  $mm.hidden = false;
  if (matchMedia('(max-width: 760px)').matches) { $mm.style.removeProperty('left'); $mm.style.removeProperty('top'); return; } // a bottom sheet
  $mm.style.left = Math.max(8, Math.min(above ? r.right - $mm.offsetWidth : r.left, innerWidth - $mm.offsetWidth - 8)) + 'px';
  const h = $mm.offsetHeight;
  const top = above || r.bottom + h + 8 > innerHeight ? r.top - h - 6 : r.bottom + 4;
  $mm.style.top = Math.max(8, top) + 'px';
}

// The options in view: the chat's list, or a picker's (with its saved model kept).
function menuOptions() {
  const q = $('model-filter').value;
  if (!models.picker) {
    const l = models.list || [], ql = q.trim().toLowerCase();
    const vis = (ql ? l.filter((m) => m.toLowerCase().includes(ql)) : l).map((m) => ({ id: m, listed: true }));

    return vis;
  }
  const c = cats.state[models.picker.role];
  return pickerOptions(c?.models || [], formModel(models.picker.form), q);
}

const effortNames = { none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium', high: 'High', xhigh: 'Extra high', max: 'Max' };
export function renderModels() {
  const efforts = (models.efforts || []).filter((e) => Object.hasOwn(effortNames, e));
  render($('model-effort'), !models.picker && efforts.length ? html`
    <label class="model-effort" for="effort-picker">Reasoning effort
      <select class="select" id="effort-picker">
        <option value="default">Runner default</option>
        ${efforts.map((e) => html`<option value="${e}">${effortNames[e]}</option>`)}
      </select>
    </label>` : html``);
  const picker = $('effort-picker');
  if (picker) picker.value = efforts.includes(models.effort) ? models.effort : 'default';
  const opts = menuOptions();
  models.sel = Math.min(models.sel, Math.max(0, opts.length - 1));
  const cur = models.picker ? formModel(models.picker.form) : models.current;
  const opt = (o, i) => html`<button type="button" role="option" id="mopt-${i}" class="model-opt ${i === models.sel ? 'is-sel' : ''}" aria-selected="${o.id === cur ? 'true' : 'false'}" data-model="${o.id}">
    <span>${o.typed ? `Use “${o.id}”` : o.id}</span>${o.id === cur ? html`<sol-icon name="check"></sol-icon>` : !o.listed && !o.typed ? html`<em class="why">not listed</em>` : ''}</button>`;
  $('model-filter').setAttribute('aria-activedescendant', opts.length ? `mopt-${models.sel}` : '');
  if (!models.picker) {
    render($('model-list'), models.list === null
      ? html`<p class="why model-note">Asking your endpoint for its models…</p>`
      : html`<p class="why model-note">${models.session ? 'This chat · Current model: ' : 'New chat · Model: '}${models.current || 'unavailable'}</p>
        ${models.error ? html`<p class="why model-note">${models.error}</p>` : ''}
        ${opts.slice(0, 200).map(opt)}
        ${!opts.length && !models.error ? html`<p class="why model-note">No matching models available.</p>` : ''}
        <button type="button" class="model-foot" data-model-settings>Providers and keys…</button>`);
    return;
  }
  const c = cats.state[models.picker.role] || { loading: true, models: [] };
  render($('model-list'), html`${c.loading ? html`<p class="why model-note" role="status">Asking ${hostOf(c.base)} for its models…</p>` : ''}
    ${!c.loading && c.error ? html`<p class="why model-note" role="alert">${catalogMessage(c)}</p>` : ''}
    ${!c.loading && !c.error && !c.models.length ? html`<p class="why model-note">${hostOf(c.base)} listed no models. Type a model's name to use it.</p>` : ''}
    ${opts.slice(0, 300).map(opt)}
    <div class="model-foot-row"><button type="button" class="model-foot" data-picker-refresh>Refresh</button>
      <button type="button" class="model-foot" data-picker-manual>Enter manually</button></div>`);
}

export const hostOf = (u) => { try { return new URL(u).host || u; } catch { return u || 'the endpoint'; } };
export function catalogMessage(c) {
  if (c.unsupported) return `${hostOf(c.base)} doesn't list its models. Enter the model's name by hand.`;
  if (c.auth) return `${hostOf(c.base)} refused the request: type this endpoint's API key above, then Refresh.`;
  return `Couldn't list the models: ${c.error}`;
}

async function pickModel(name) {
  $mm.hidden = true;
  if (models.picker) { setFormModel(models.picker.form, name); models.picker.anchor.focus(); models.picker = null; return; }
  if (models.session !== state.cur || !name) return;
  if (!state.cur) { state.draftModel = name; renderHead(); $text.focus(); return; }
  await chatCommand('model', name);
}

export async function chatCommand(op, model = '') {
  const session = state.cur;
  if (!session || state.libChat) { toast('Open a runner chat first.'); return; }
  if (op === 'model' && !model) { await openModelMenu(); return; }
  if (state.sending) return;
  state.sending = true;
  try {
    const out = await call('raygent.chat_control', { session, op, model });
    if (state.cur !== session) return;
    if (op === 'model') {
      const row = info();
      if (row) row.model_override = out.current;
      renderHead();
    }
    toast(out.notice || `This chat uses ${out.current}`);
  } catch (e) { fail(e); } finally { state.sending = false; }
}

export function closeModelMenu() { if ($mm.hidden) return; $mm.hidden = true; if (models.picker?.anchor?.isConnected) models.picker.anchor.focus(); else $text.focus(); models.picker = null; }
$('model-effort').addEventListener('change', async (e) => {
  const pick = e.target.closest('#effort-picker');
  if (!pick || models.picker || state.sending || models.session !== state.cur) return;
  const session = state.cur, model = models.current;
  pick.disabled = true;
  state.sending = true;
  try {
    const out = await call('raygent.chat_control', { session, op: 'effort', model: model + ' ' + pick.value });
    if (models.session !== session || state.cur !== session || models.current !== model || models.picker) return;
    models.effort = out.effort || '';
    models.efforts = out.efforts || [];
    toast(models.effort ? 'Reasoning effort: ' + effortNames[models.effort] : 'Using runner default effort');
  } catch (err) { fail(err); }
  finally {
    state.sending = false;
    pick.disabled = false;
    if (pick.isConnected) pick.value = models.effort || 'default';
  }
});

$('model-chip').addEventListener('click', (e) => { e.stopPropagation(); if ($mm.hidden || models.picker) openModelMenu(); else $mm.hidden = true; });
$('model-filter').addEventListener('input', () => { models.sel = 0; renderModels(); });
$('model-filter').addEventListener('keydown', (e) => {
  const opts = menuOptions();
  if (e.key === 'ArrowDown') { e.preventDefault(); models.sel = Math.min(opts.length - 1, models.sel + 1); renderModels(); $('mopt-' + models.sel)?.scrollIntoView({ block: 'nearest' }); }
  if (e.key === 'ArrowUp') { e.preventDefault(); models.sel = Math.max(0, models.sel - 1); renderModels(); $('mopt-' + models.sel)?.scrollIntoView({ block: 'nearest' }); }
  if (e.key === 'Enter') { e.preventDefault(); const o = opts[models.sel]; if (o) pickModel(o.id); }
  if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeModelMenu(); }
});

$('model-list').addEventListener('click', (e) => {
  if (e.target.closest('[data-model-settings]')) { $mm.hidden = true; openSettings('models'); return; }
  if (e.target.closest('[data-picker-refresh]')) { if (models.picker) refreshCatalog(models.picker.role, models.picker.form, true); return; }
  if (e.target.closest('[data-picker-manual]')) { if (models.picker) { const f = models.picker.form; $mm.hidden = true; models.picker = null; setManual(f, true); } return; }
  const b = e.target.closest('[data-model]');
  if (b) pickModel(b.dataset.model);
});

document.addEventListener('click', (e) => { if (!$mm.hidden && !e.target.closest('#model-menu') && !e.target.closest('#model-chip') && !e.target.closest('[data-picker]')) { $mm.hidden = true; models.picker = null; } }, true);
$who.addEventListener('click', (e) => { const b = e.target.closest('[data-menu-cur]'); if (b && state.cur) { e.stopPropagation(); showMenu(b, state.cur); } });
