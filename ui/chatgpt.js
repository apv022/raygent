// Sign in with ChatGPT.
import { toast } from '/kit/kit.js';
import { loadStatus, renderSettings } from '/settings.js';
import { call, html } from '/sol.js';
import { $, state } from '/state.js';

// ---------- Sign in with ChatGPT (optional; API keys are set up in Model above) ----------

// state.gpt: the sign-in as raygent.chatgpt reports it; null hides the section (not built
// here), {error} says why it can't be used on this device.
export async function loadGPT() {
  try { state.gpt = await call('raygent.chatgpt', {}); }
  catch (e) { state.gpt = e && e.code === 'not_implemented' ? null : { error: e.message || String(e) }; }
}

export function gptSection() {
  const g = state.gpt;
  if (!g) return '';
  const when = (t) => t ? new Date(t).toLocaleString() : '';
  const inUse = (g.roles || []).length
    ? `In use for the ${g.roles.map((r) => r === 'main' ? 'main' : 'cheap').join(' and ')} model.`
    : 'Not in use yet: the models above still use their own endpoints.';
  let body;
  if (g.error) {
    body = html`<p class="why gpt-error" role="alert">${g.error}</p>`;
  } else if (g.pending) {
    body = html`<p class="why" data-gpt-state="pending">Waiting for you to finish signing in in the browser.</p>
      <div class="row-actions"><a class="mini" href="${g.url}" target="_blank" rel="noopener noreferrer">Open the sign-in page again</a></div>`;
  } else if (!g.signed_in) {
    body = html`<p class="why" data-gpt-state="out">Not signed in.</p>
      <div class="row-actions"><button type="button" class="save" data-gpt="login">Sign in with ChatGPT</button></div>`;
  } else {
    body = html`<p class="why" data-gpt-state="in">Signed in as <strong>${g.email || g.account || 'your ChatGPT account'}</strong>.
        ${g.plan_usage ? 'Plan usage granted.' : 'Plan usage was NOT granted: sign out and sign in again, and allow it.'} ${inUse}</p>
      <form class="explain" data-gpt-use><input name="model" aria-label="Model your plan offers" placeholder="Model your plan offers, e.g. gpt-5" value="${(g.roles || []).includes('main') ? (state.settings?.main?.model || '') : ''}" required>
        <button type="submit" class="mini mini-go">Use for the main model</button></form>
      <div class="row-actions"><button type="button" class="mini" data-gpt="logout">Sign out</button></div>`;
  }
  return html`<section class="sec" id="gpt-sec"><h2>Sign in with ChatGPT</h2>
    <p class="why">Optional: your ChatGPT plan pays for Raygent's model calls instead of an API key. If the plan refuses a call (a usage limit, say), the call fails and says why; Raygent never falls back to an API key, a paid API or another model. Tokens stay on this device.</p>
    ${body}
    ${g.login_error ? html`<p class="why gpt-error" role="alert" data-gpt-error="login">Sign-in failed: ${g.login_error}</p>` : ''}
    ${g.last_error ? html`<p class="why gpt-error" role="alert" data-gpt-error="plan">Last ChatGPT problem (${when(g.last_error_at)}): ${g.last_error}</p>` : ''}
  </section>`;
}

// gptFollow waits for a browser sign-in to finish (each call returns within two minutes).
export async function gptFollow() {
  for (let i = 0; i < 6 && state.gpt && state.gpt.pending; i++) {
    try { state.gpt = await call('raygent.chatgpt_wait', {}); } catch (e) { state.gpt = { error: e.message || String(e) }; }
    if (!$('settings').hidden) renderSettings();
  }
  if (state.gpt?.signed_in) { toast('Signed in with ChatGPT.'); await loadStatus(); }
}
