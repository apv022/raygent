// Rendering helpers over sol.js: patch() updates a tree in place instead of replacing it, so an
// open card, a selection, a scroll position or the keyboard focus survives a new event.
import { render } from '/sol.js';

/** patch makes el's children match html`` output, reusing the elements that are already there. */
export function patch(el, safe) {
  const box = document.createElement(el.tagName === 'UL' ? 'ul' : 'div');
  render(box, safe);
  // A log that was scrolled to its end stays there as it grows.
  const tails = [...el.querySelectorAll('[data-tail]')].filter((t) => t.scrollHeight - t.scrollTop - t.clientHeight < 24);
  children(el, box);
  for (const t of el.querySelectorAll('[data-tail]')) if (tails.includes(t) || !t.dataset.tail) { t.dataset.tail = 'on'; t.scrollTop = t.scrollHeight; }
}

const keyOf = (n) => (n.nodeType === 1 ? n.getAttribute('data-key') || n.id || '' : '');

function children(a, b) {
  const keyed = new Map();
  for (const n of a.childNodes) { const k = keyOf(n); if (k) keyed.set(k, n); }
  let cur = a.firstChild;
  for (const n of [...b.childNodes]) {
    const k = keyOf(n);
    let m = k ? keyed.get(k) : null;
    if (!m && !k) { m = cur; while (m && keyOf(m) && m.nodeType === 1) m = m.nextSibling; if (m && !same(m, n)) m = null; }
    if (m && same(m, n)) {
      if (m === cur) cur = cur.nextSibling; else a.insertBefore(m, cur);
      node(m, n);
      if (k) keyed.delete(k);
    } else a.insertBefore(n, cur);
  }
  while (cur) { const next = cur.nextSibling; cur.remove(); cur = next; }
}

const same = (m, n) => m.nodeType === n.nodeType && m.nodeName === n.nodeName;

function node(a, b) {
  if (a.nodeType !== 1) { if (a.nodeValue !== b.nodeValue) a.nodeValue = b.nodeValue; return; }
  if (a.isEqualNode(b)) return;
  for (const { name } of [...a.attributes]) if (!b.hasAttribute(name) && name !== 'style' && name !== 'data-tail') a.removeAttribute(name);
  for (const { name, value } of b.attributes) if (a.getAttribute(name) !== value && !(name === 'data-tail' && a.dataset.tail)) a.setAttribute(name, value);
  for (const p of b.style) a.style.setProperty(p, b.style.getPropertyValue(p));
  if (a.hasAttribute('data-keep') || a.nodeName.includes('-')) return; // it, or the element itself (sol-icon), draws what is inside
  if (a === document.activeElement && /^(INPUT|TEXTAREA|SELECT)$/.test(a.nodeName)) return;
  children(a, b);
}

/** ticking elements show time passing: <time data-since="ISO"> is updated once a second. */
export function startTicks(format) {
  const tick = () => { for (const t of document.querySelectorAll('[data-since]')) { const v = format(Date.now() - Date.parse(t.dataset.since)); if (t.textContent !== v) t.textContent = v; } };
  setInterval(() => { if (!document.hidden) tick(); }, 1000);
}
