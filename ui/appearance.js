// Light, dark or Sol's theme, remembered on this device.
import { html, raw } from '/sol.js';

const appearances = { auto: 'Monochrome · system', light: 'Monochrome · light', dark: 'Monochrome · dark', sol: 'Follow Sol' };
export function setAppearance(choice) {
  const current = Object.hasOwn(appearances, choice) ? choice : 'auto';
  document.documentElement.dataset.appearance = current;
  try { localStorage.setItem('raygent.appearance', current); } catch {}
}
try { setAppearance(localStorage.getItem('raygent.appearance')); } catch { setAppearance('auto'); }
// Standalone Android uses native safe bounds. Its bar background follows
// the active page appearance even when it differs from the system theme.
if (globalThis.RaygentAndroid?.refreshSystemBars) {
  const refresh = () => RaygentAndroid.refreshSystemBars();
  new MutationObserver(refresh).observe(document.documentElement, {
    attributes:true, attributeFilter:['data-appearance','data-theme'],
  });
  matchMedia('(prefers-color-scheme: dark)').addEventListener('change', refresh);
}

export function appearancePanel() {
  return html`<section class="sec"><h2>Appearance</h2>
    <label>This device <select class="select" data-appearance-choice>
      ${Object.entries(appearances).map(([key, name]) => html`<option value="${key}" ${document.documentElement.dataset.appearance === key ? raw('selected') : ''}>${name}</option>`)}
    </select></label>
    <p class="why">Follow Sol matches the theme in Sol Home.</p>
  </section>`;
}
