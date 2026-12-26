// The main area shows one page at a time: the conversation, Settings, Schedules or Memory.
import { closeCanvas } from '/canvas.js';
import { closeDrawer, seeSchedule } from '/sidebar.js';
import { $, $app } from '/state.js';
import { dictating } from '/voice.js';

const PAGES = ['chat', 'settings', 'schedules', 'learned'];
let shown = 'chat';

export const page = () => shown;

export function showPage(name) {
  if (name === shown) return;
  if (name !== 'chat') { dictating.discard(); closeDrawer(false); closeCanvas(); }
  document.dispatchEvent(new CustomEvent('leavepage', { detail: shown })); // a page may have an open form
  shown = name;
  for (const p of PAGES) $(p).hidden = p !== name;
  $app.dataset.page = name;
  for (const [id, p] of [['schedules-btn', 'schedules'], ['learned-btn', 'learned'], ['status-btn', 'settings']]) {
    if (p === name) $(id).setAttribute('aria-current', 'page'); else $(id).removeAttribute('aria-current');
  }
  if (name === 'chat') seeSchedule();
  else $(name).querySelector('.chat-head button')?.focus({ preventScroll: true });
}

export function closePage() { if (shown === 'chat') return false; showPage('chat'); return true; }

document.addEventListener('click', (e) => { if (e.target.closest('[data-page-back]')) closePage(); });
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && !e.defaultPrevented && shown !== 'chat' && !document.querySelector('dialog[open], :popover-open') && !e.target.closest?.('input, textarea, select')) closePage();
});
