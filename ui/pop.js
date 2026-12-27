// One popover for the context bar: a small panel under its button on a wide window, a bottom
// sheet on a phone. It is a native modal dialog, so the keyboard stays inside, Escape closes it
// and focus goes back to the button. One at a time.
import { html, render } from '/sol.js';
import { $ } from '/state.js';

const $pop = $('pop');
const PHONE = matchMedia('(max-width: 760px)');
let cur = null; // { anchor, onclose }

export const popOpen = () => $pop.open;
export const popAnchor = () => cur?.anchor || null;

/** openPop shows body (html``) under anchor and returns the panel's content element. */
export function openPop(anchor, { title, body, className = '', onclose } = {}) {
  if ($pop.open) closePop();
  cur = { anchor, onclose };
  $pop.className = 'pop ' + className;
  render($pop, html`<div class="pop-grab" aria-hidden="true"></div><div class="pop-head"><h2 id="pop-title">${title}</h2></div><div class="pop-body"></div>`);
  const el = $pop.querySelector('.pop-body');
  render(el, body);
  anchor.setAttribute('aria-expanded', 'true');
  $pop.showModal();
  place();
  (el.querySelector('[autofocus], [aria-checked="true"], [aria-current="true"]') || el.querySelector('button:not(:disabled), input, a, select') || $pop).focus({ preventScroll: true });
  return el;
}

/** setPop replaces the content of the open popover, if anchor still owns it. */
export function setPop(anchor, body) {
  if (!$pop.open || cur?.anchor !== anchor) return null;
  const el = $pop.querySelector('.pop-body');
  const focus = document.activeElement?.dataset?.pop;
  render(el, body);
  place();
  if (focus) el.querySelector(`[data-pop="${CSS.escape(focus)}"]`)?.focus({ preventScroll: true });
  else if (!$pop.contains(document.activeElement)) $pop.focus();
  return el;
}

export function closePop() { if (!$pop.open) return false; $pop.close(); return true; }

function place() {
  if (!cur || !$pop.open) return;
  if (PHONE.matches || !cur.anchor.isConnected) { $pop.style.removeProperty('left'); $pop.style.removeProperty('top'); return; }
  const r = cur.anchor.getBoundingClientRect(), w = $pop.offsetWidth, h = $pop.offsetHeight;
  $pop.style.left = Math.max(8, Math.min(r.left, innerWidth - w - 8)) + 'px';
  const under = r.bottom + 6, over = r.top - h - 6; // over the button when there is no room under it
  $pop.style.top = Math.max(8, under + h <= innerHeight - 8 ? under : over >= 8 ? over : innerHeight - h - 8) + 'px';
}
addEventListener('resize', place);
$pop.addEventListener('toggle', place, true); // a fold inside opened or closed

$pop.addEventListener('close', () => {
  const was = cur;
  cur = null;
  $pop.style.removeProperty('translate');
  if (!was) return;
  was.anchor.setAttribute('aria-expanded', 'false');
  if (was.anchor.isConnected && !was.anchor.hidden) was.anchor.focus({ preventScroll: true });
  was.onclose?.();
});
$pop.addEventListener('click', (e) => { if (e.target === $pop) closePop(); });
$pop.addEventListener('keydown', (e) => {
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
  if (/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.nodeName) && e.target.type !== 'search') return;
  const items = [...$pop.querySelectorAll('button:not(:disabled), a[href], input[type=search]')];
  if (!items.length) return;
  e.preventDefault();
  const i = items.indexOf(document.activeElement);
  items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length].focus();
});
// Drag the sheet down to close it.
$pop.addEventListener('pointerdown', (e) => {
  if (!PHONE.matches || !e.target.closest('.pop-grab, .pop-head')) return;
  const y0 = e.clientY;
  let dy = 0;
  const move = (m) => { dy = Math.max(0, m.clientY - y0); $pop.style.translate = `0 ${dy}px`; };
  const end = () => {
    removeEventListener('pointermove', move); removeEventListener('pointerup', end); removeEventListener('pointercancel', end);
    $pop.style.removeProperty('translate');
    if (dy > 80) closePop();
  };
  addEventListener('pointermove', move); addEventListener('pointerup', end); addEventListener('pointercancel', end);
});
