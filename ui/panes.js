// Drag handles for the history and the canvas.
import { clampPane } from '/lib.js';
import { $, $app } from '/state.js';

// ---------- resizable panes ----------
// The history sidebar and the Canvas can be dragged wider or narrower on a desktop window (the
// phone layouts have no side-by-side panes). Pointer drag and the arrow keys both work (Shift
// for big steps, Home/End for the limits); the width is clamped so the chat and composer stay
// usable, and remembered per browser.
function resizer(id, { cssVar, key, min, max, keep, dflt, edge, other }) {
  const el = $(id);
  const total = () => innerWidth - (other?.() || 0);
  const apply = (w, save) => {
    w = clampPane(w, min, max, total(), keep);
    $app.style.setProperty(cssVar, w + 'px');
    el.setAttribute('aria-valuemin', String(min));
    el.setAttribute('aria-valuemax', String(Math.max(min, Math.min(max, total() - keep))));
    el.setAttribute('aria-valuenow', String(w));
    if (save) localStorage.setItem(key, String(w));
    return w;
  };
  const cur = () => parseFloat(getComputedStyle($app).getPropertyValue(cssVar)) || dflt;
  const saved = parseFloat(localStorage.getItem(key));
  if (Number.isFinite(saved)) apply(saved, false); else el.setAttribute('aria-valuenow', String(dflt));
  el.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    el.setPointerCapture(e.pointerId);
    el.classList.add('is-drag');
    const x0 = e.clientX, w0 = edge === 'left' ? el.parentElement.getBoundingClientRect().width : cur();
    const move = (m) => apply(w0 + (edge === 'left' ? x0 - m.clientX : m.clientX - x0), false);
    const up = () => { el.classList.remove('is-drag'); el.removeEventListener('pointermove', move); el.removeEventListener('pointerup', up); el.removeEventListener('pointercancel', up); apply(cur(), true); };
    el.addEventListener('pointermove', move); el.addEventListener('pointerup', up); el.addEventListener('pointercancel', up);
  });
  el.addEventListener('keydown', (e) => {
    const step = e.shiftKey ? 64 : 16;
    const grow = edge === 'left' ? 'ArrowLeft' : 'ArrowRight', shrink = edge === 'left' ? 'ArrowRight' : 'ArrowLeft';
    const w = parseFloat(el.getAttribute('aria-valuenow')) || dflt;
    if (e.key === grow) apply(w + step, true);
    else if (e.key === shrink) apply(w - step, true);
    else if (e.key === 'Home') apply(min, true);
    else if (e.key === 'End') apply(max, true);
    else if (e.key === 'Enter' || e.key === 'Escape') apply(dflt, true);
    else return;
    e.preventDefault();
  });
  addEventListener('resize', () => { const v = parseFloat(el.getAttribute('aria-valuenow')); if (v) apply(v, false); });
}
resizer('side-resizer', { cssVar: '--side-w', key: 'raygent.sidew', min: 200, max: 480, keep: 560, dflt: 272, edge: 'right' });
resizer('canvas-resizer', { cssVar: '--canvas-w', key: 'raygent.canvasw', min: 320, max: 900, keep: 460, dflt: 480, edge: 'left',
  other: () => ($app.dataset.side === 'closed' ? 0 : parseFloat(getComputedStyle($app).getPropertyValue('--side-w')) || 272) });
