// Raygent UI. Everything it does is an action (sol.call), an owner-only request or a read-only event
// stream the app serves (/api/...). Every value that came from data reaches the DOM through html``
// (escaped); model text goes through markdown(), which escapes before it formats. This file only
// starts the page: each part lives in its own module.
import { open, renderAll, renderHead, restoreDraft } from '/chat.js';
import { enterCoder } from '/coder.js';
import { startTicks } from '/dom.js';
import { fmtClock, fmtSpan } from '/lib.js';
import { loadLearned } from '/memory.js';
import { loadSettings, loadStatus, showStatus } from '/settings.js';
import { listStream, renderSessions } from '/sidebar.js';
import { $, state } from '/state.js';
import { loadWorkspace } from '/workspace.js';
import '/native.js';
import '/panes.js';

// ---------- start ----------

listStream();
startTicks((ms, t) => (t.classList.contains('plan-e') ? fmtSpan : fmtClock)(ms));
loadStatus().then((s) => {
  if (s && !s.remote) loadLearned();
  renderHead();
  if (s) {
    $('foot-node').textContent = s.node || 'Raygent';
    $('foot-model').textContent = s.remote || s.model_configured ? s.model : 'Set up a model';
    if (!s.model_configured && !s.remote) showStatus();
  }
});

{
  const pending = sessionStorage.getItem('raygent.coderDraft');
  if (pending) {
    sessionStorage.removeItem('raygent.coderDraft');
    try { const p = JSON.parse(pending); loadSettings(false).then(() => enterCoder(p.draft, { device_name: state.settings?.host_name }, p.project, p.legacy)); } catch {}
  }
}
restoreDraft(state.cur);
if (state.cur) open(state.cur); else { renderAll(true); renderSessions(); if (state.mode === 'coder') loadWorkspace(null); }

// The desktop assistant window (assist.html) leaves one unsent draft in this tab's sessionStorage.
// Take it once; it is placed in the assistant composer and never sent by itself.
function takeAssistDraft() {
  const raw = sessionStorage.getItem('raygent.assist.draft');
  if (!raw) return;
  sessionStorage.removeItem('raygent.assist.draft');
  try {
    const { draft, note } = JSON.parse(raw);
    globalThis.raygentFocusPrompt(draft, note);
  } catch { /* malformed: dropped */ }
}
setTimeout(takeAssistDraft, 0);
