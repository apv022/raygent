// Names for icon buttons. Shows the button's own label beside it when the mouse rests on it or the keyboard
// reaches it, so an icon never has to be guessed. One listener for the whole page: buttons added later work too.
//   <button class="ui-button ui-icon-button" data-variant="quiet" aria-label="Copy link">…</button>
// Covers .ui-icon-button, .ui-toggle and a [data-collapse] button while its words are hidden. data-ui-tip="Text"
// puts one on anything else (or says more than the label); data-ui-tip="off" turns it off, also for a whole part
// of the page. The tip is decorative (aria-hidden): the accessible name is the button's label. A finger gets no
// tip, so on a phone an icon alone must be one everybody knows, or carry its word.

const TARGET = '[data-ui-tip], .ui-icon-button, .ui-toggle, .ui-button[data-collapse]';
const DELAY = 450;

export function init(root = document) {
  const doc = root.ownerDocument ?? root;
  if (!('popover' in doc.defaultView.HTMLElement.prototype)) return () => {};
  const ac = new AbortController();
  const on = (el, type, fn, opts) => el.addEventListener(type, fn, {signal: ac.signal, ...opts});
  const tip = doc.createElement('div');
  tip.className = 'ui-tooltip';
  tip.popover = 'manual';
  tip.setAttribute('aria-hidden', 'true');
  let current = null, timer = 0, lastShown = 0;

  function textFor(el) {
    if (el.closest('[data-ui-tip="off"]') || el.title || el.getAttribute('aria-expanded') === 'true') return '';
    if (el.dataset.uiTip) return el.dataset.uiTip;
    if (el.matches('[data-collapse]')) {
      const words = el.querySelector('.ui-button-label');
      return words && words.offsetWidth <= 1 ? words.textContent.trim() : '';
    }
    return el.getAttribute('aria-label') ?? '';
  }
  function show(el) {
    const text = el.isConnected ? textFor(el) : '';
    if (!text) return;
    current = el;
    tip.textContent = text;
    // A modal dialog makes everything outside it inert, so the tip goes in with the button.
    const home = el.closest('dialog[open]') ?? doc.body;
    if (tip.parentNode !== home) home.append(tip);
    if (!tip.matches(':popover-open')) tip.showPopover();
    const b = el.getBoundingClientRect(), t = tip.getBoundingClientRect(), gap = 6, edge = 8;
    const vw = doc.documentElement.clientWidth;
    const below = b.bottom + gap + t.height <= doc.defaultView.innerHeight - edge;
    tip.style.left = `${Math.round(Math.max(edge, Math.min(vw - t.width - edge, b.left + (b.width - t.width) / 2)))}px`;
    tip.style.top = `${Math.round(below ? b.bottom + gap : b.top - gap - t.height)}px`;
  }
  function hide() {
    clearTimeout(timer);
    if (current) lastShown = Date.now();
    current = null;
    if (tip.matches(':popover-open')) tip.hidePopover();
  }

  on(root, 'pointerover', e => {
    if (e.pointerType !== 'mouse') return;
    if (tip.contains(e.target)) { clearTimeout(timer); return; }
    const el = e.target.closest?.(TARGET);
    if (el && el === current) { clearTimeout(timer); return; }
    clearTimeout(timer);
    if (current) timer = setTimeout(hide, 120);
    if (!el) return;
    // Moving along a row of icons names each one at once; the first takes a moment, so tips don't flicker by.
    const wait = current || Date.now() - lastShown < 400 ? 60 : DELAY;
    clearTimeout(timer);
    timer = setTimeout(() => { hide(); show(el); }, wait);
  });
  on(doc.documentElement, 'pointerleave', hide);
  on(root, 'focusin', e => {
    hide();
    const el = e.target.closest?.(TARGET);
    if (el === e.target && el.matches(':focus-visible')) show(el);
  });
  on(root, 'focusout', hide);
  on(root, 'pointerdown', hide, {capture: true});
  on(root, 'click', hide, {capture: true});
  on(root, 'keydown', e => { if (e.key === 'Escape') hide(); }, {capture: true});
  on(doc, 'scroll', hide, {capture: true, passive: true});

  return function destroy() { hide(); tip.remove(); ac.abort(); };
}
