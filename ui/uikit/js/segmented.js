// Exclusive toggle groups: .ui-segmented and .ui-chips[data-ui-single] act like radio groups made
// of buttons with aria-pressed. One is pressed at a time; Left and Right move and press.
//   <div class="ui-segmented" role="group" aria-label="Mode" data-ui-segmented>
//     <button type="button" aria-pressed="true" value="list">List</button> …
// Fires `ui:change` ({detail: {value, button}}) on the group. init(root) returns destroy().

const GROUPS = '[data-ui-segmented], .ui-chips[data-ui-single]';

export function select(group, button) {
  for (const b of group.querySelectorAll(':scope > button')) b.setAttribute('aria-pressed', String(b === button));
  group.dispatchEvent(new CustomEvent('ui:change', {bubbles: true, detail: {value: button.value || button.dataset.value || button.textContent.trim(), button}}));
}

export function init(root = document) {
  const ac = new AbortController();
  for (const group of root.querySelectorAll(GROUPS)) {
    group.addEventListener('click', e => {
      const b = e.target.closest('button');
      if (!b || b.parentElement !== group || b.disabled || b.getAttribute('aria-pressed') === 'true') return;
      select(group, b);
    }, {signal: ac.signal});
    group.addEventListener('keydown', e => {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      const list = [...group.querySelectorAll(':scope > button:not(:disabled)')];
      const i = list.indexOf(e.target);
      if (i < 0) return;
      const rtl = getComputedStyle(group).direction === 'rtl';
      const step = (e.key === 'ArrowRight') !== rtl ? 1 : -1;
      const next = list[(i + step + list.length) % list.length];
      e.preventDefault(); next.focus(); select(group, next);
    }, {signal: ac.signal});
  }
  return function destroy() { ac.abort(); };
}
