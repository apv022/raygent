// Checkmark choice: pick one of a few values from a menu next to a control (a bottom sheet on
// phones). Use it for a setting with a handful of values instead of one button per value.
//
//   import {choose, bindChoice} from '/ui/js/choice.js';
//   const v = await choose(button, {title: 'Sleep timer', value: 0, options: [
//     {value: 0, label: 'Off'}, {value: 15, label: '15 minutes'},
//     {value: 'end', label: 'End of track', hint: 'Stops when this one finishes'}]});
//   // v is the picked value, or null when dismissed (Escape, a click outside)
//
//   <button class="ui-setting" type="button" id="speed"><span class="ui-setting-text"><span class="ui-setting-title">Playback speed</span></span></button>
//   bindChoice(document.getElementById('speed'), {value: 1, options, onChange: v => { audio.playbackRate = v; }});
//
// Declarative: <button class="ui-setting" data-ui-choice='{"value":"auto","options":[{"value":"auto","label":"Automatic"}, …]}'>
// fires `ui:choice` ({detail: {value}}) on the row after a change. init(root) wires those and returns destroy().
import {icon} from './icon.js';

const supportsPopover = typeof HTMLElement !== 'undefined' && 'popover' in HTMLElement.prototype;
let openChoice = null; // {menu, finish}

/** Shows the menu next to `anchor`. Resolves with the chosen value, or null when dismissed. */
export function choose(anchor, {title = '', options = [], value} = {}) {
  openChoice?.finish(null);
  const doc = anchor.ownerDocument;
  return new Promise(resolve => {
    const menu = doc.createElement('div');
    menu.className = 'ui-choice';
    menu.setAttribute('role', 'menu');
    if (supportsPopover) menu.popover = 'auto';
    if (title) {
      menu.setAttribute('aria-label', title);
      const t = doc.createElement('div'); t.className = 'ui-choice-title'; t.textContent = title; t.setAttribute('aria-hidden', 'true');
      menu.append(t);
    }
    const items = [];
    for (const o of options) {
      const b = doc.createElement('button');
      b.type = 'button';
      b.setAttribute('role', 'menuitemradio');
      b.setAttribute('aria-checked', String(Object.is(o.value, value)));
      b.disabled = !!o.disabled;
      const label = doc.createElement('span'); label.className = 'ui-choice-label'; label.textContent = o.label;
      b.append(label, icon('check', doc));
      if (o.hint) { const h = doc.createElement('span'); h.className = 'ui-choice-hint'; h.textContent = o.hint; b.append(h); }
      b.addEventListener('click', () => finish(o.value));
      items.push(b); menu.append(b);
    }
    const ac = new AbortController();
    let done = false;
    function finish(v) {
      if (done) return;
      done = true; openChoice = null; ac.abort();
      if (supportsPopover) { try { if (menu.matches(':popover-open')) menu.hidePopover(); } catch { /* already closed */ } }
      menu.remove();
      if (anchor.isConnected) anchor.focus({preventScroll: true});
      anchor.setAttribute('aria-expanded', 'false');
      resolve(v);
    }
    menu.addEventListener('keydown', e => {
      const live = items.filter(b => !b.disabled), i = live.indexOf(doc.activeElement);
      let n = -1;
      if (e.key === 'ArrowDown') n = (i + 1) % live.length; else if (e.key === 'ArrowUp') n = (i - 1 + live.length) % live.length;
      else if (e.key === 'Home') n = 0; else if (e.key === 'End') n = live.length - 1;
      else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); finish(null); return; }
      else if (e.key === 'Tab') { finish(null); return; }
      if (n >= 0 && live.length) { e.preventDefault(); live[n].focus(); }
    }, {signal: ac.signal});
    // inside an open modal dialog the menu joins it, so it is not inert
    (anchor.closest('dialog[open]') || doc.body).append(menu);
    if (supportsPopover) {
      menu.addEventListener('toggle', e => { if (e.newState === 'closed') finish(null); }, {signal: ac.signal});
      menu.showPopover();
    } else {
      menu.style.position = 'fixed'; menu.style.display = 'flex'; menu.style.zIndex = '40';
      doc.addEventListener('pointerdown', e => { if (!menu.contains(e.target)) finish(null); }, {capture: true, signal: ac.signal});
    }
    anchor.setAttribute('aria-haspopup', 'menu');
    anchor.setAttribute('aria-expanded', 'true');
    place(menu, anchor);
    openChoice = {menu, finish};
    (items.find(b => b.getAttribute('aria-checked') === 'true' && !b.disabled) || items.find(b => !b.disabled))?.focus({preventScroll: true});
  });
}

function place(menu, anchor) {
  const win = anchor.ownerDocument.defaultView, m = 8;
  const a = anchor.getBoundingClientRect();
  menu.style.position = 'fixed'; menu.style.margin = '0'; menu.style.inset = 'auto';
  const r = menu.getBoundingClientRect();
  let left = a.right - r.width, top = a.bottom + 6;
  if (top + r.height > win.innerHeight - m && a.top - r.height - 6 > m) top = a.top - r.height - 6;
  left = Math.max(m, Math.min(left, win.innerWidth - r.width - m));
  top = Math.max(m, Math.min(top, win.innerHeight - r.height - m));
  menu.style.left = left + 'px'; menu.style.top = top + 'px';
}

/**
 * Makes a row pick its value with choose(). The row gets a chevron and a .ui-setting-value showing
 * the current option's `short` or `label`. Returns {value, set(v)}; set() changes the row without
 * calling onChange. The menu title defaults to the row's .ui-setting-title.
 */
export function bindChoice(row, {title, options = [], value, onChange} = {}) {
  const doc = row.ownerDocument;
  let out = row.querySelector('.ui-setting-value');
  if (!out) { out = doc.createElement('span'); out.className = 'ui-setting-value'; row.append(out); }
  row.setAttribute('data-chevron', '');
  row.setAttribute('aria-haspopup', 'menu');
  const api = {
    value,
    set(v) { api.value = v; const o = options.find(x => Object.is(x.value, v)); out.textContent = o ? (o.short ?? o.label) : ''; },
  };
  api.set(value);
  const onClick = async () => {
    const v = await choose(row, {title: title ?? row.querySelector('.ui-setting-title')?.textContent ?? '', options, value: api.value});
    if (v === null || Object.is(v, api.value)) return;
    api.set(v);
    onChange?.(v);
    row.dispatchEvent(new CustomEvent('ui:choice', {bubbles: true, detail: {value: v}}));
  };
  row.addEventListener('click', onClick);
  api.destroy = () => row.removeEventListener('click', onClick);
  return api;
}

/** Wires rows with data-ui-choice (JSON {value, options, title}). */
export function init(root = document) {
  const bound = [];
  for (const row of root.querySelectorAll('[data-ui-choice]')) {
    try { bound.push(bindChoice(row, JSON.parse(row.dataset.uiChoice))); } catch { /* malformed: leave the row alone */ }
  }
  return function destroy() { bound.forEach(b => b.destroy()); openChoice?.finish(null); };
}
