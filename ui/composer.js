// Sending: the message box, keyboard shortcuts, delivery that survives a lost reply.
import { placeKnown } from '/access.js';
import { clearDraft, composerKey, curMode, keepDraft, open, renderHead } from '/chat.js';
import { clientZone, newTask } from '/coder.js';
import { drivePrompt } from '/drive.js';
import { postPicture } from '/picture.js';
import { picture, withFiles } from '/files.js';
import { toast } from '/kit/kit.js';
import { libraryPrompt, sendsOnKey } from '/lib.js';
import { chatCommand } from '/models.js';
import { queueMessage } from '/plan.js';
import { PHONE, openDrawer, renderSessions, setSide, startNew } from '/sidebar.js';
import { call } from '/sol.js';
import { $, $sessions, $text, fail, state } from '/state.js';
import { dictating, said, voice } from '/voice.js';

// ---------- composer ----------

export function autosize() {
  $text.style.height = 'auto';
  $text.style.height = Math.min($text.scrollHeight, 240) + 'px';
  $('compose').dataset.lines = $text.scrollHeight > 44 ? 'many' : 'one';
}

$text.addEventListener('input', () => { autosize(); renderHead(); keepDraft(); });
$text.addEventListener('keydown', (e) => {
  if (!sendsOnKey(e)) return;
  e.preventDefault();
  if ((e.ctrlKey || e.metaKey) && !$('queue-send').hidden) $('queue-send').click(); else $('compose').requestSubmit();
});
// Send now reaches the model at its next step. This keeps the message until the work is done.
$('queue-send').addEventListener('click', () => {
  if (dictating.active || !state.cur || (!$text.value.trim() && !state.files.length)) return;
  if (picture()) return toast('Pictures cannot be queued. Wait for the turn to finish.', { kind: 'error' });
  queueMessage(state.cur, withFiles($text.value.trim() || 'Have a look at the attached file.'));
  $text.value = '';
  clearDraft();
  autosize();
  renderHead();
  $text.focus();
});

// Keyboard: Ctrl/Cmd+K search, Ctrl/Cmd+Shift+O new chat or task, Alt+Up/Down the previous or
// next chat in the list.
document.addEventListener('keydown', (e) => {
  const mod = e.ctrlKey || e.metaKey;
  if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    if (PHONE.matches) openDrawer(); else setSide('open');
    $('search').focus();
    $('search').select();
    return;
  }
  if (mod && e.shiftKey && e.key.toLowerCase() === 'o') { e.preventDefault(); startNew('chat'); $text.focus(); return; }
  if ((e.altKey && !mod) && (e.key === 'ArrowUp' || e.key === 'ArrowDown')) {
    const list = [...$sessions.querySelectorAll('.sess-open[data-id]')].map((x) => x.dataset.id);
    if (!list.length) return;
    e.preventDefault();
    const i = list.indexOf(state.cur);
    const next = e.key === 'ArrowUp' ? (i <= 0 ? list.length - 1 : i - 1) : (i < 0 || i >= list.length - 1 ? 0 : i + 1);
    open(list[next]);
  }
});

$('compose').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (dictating.active || (!$text.value.trim() && !state.files.length)) return;
  if (state.sending) return;
  const command = /^\/(model|compress)(?:\s+([\s\S]*))?$/.exec($text.value.trim());
  if (command) {
    const [, op, name = ''] = command;
    if (state.files.length || (op === 'compress' && name) || /\s/.test(name)) {
      toast('Use /model [name] or /compress on its own, without attachments.'); return;
    }
    $text.value = ''; clearDraft(); autosize();
    await chatCommand(op, name);
    return;
  }
  if (!state.files.length && curMode() === 'chat' && drivePrompt($text.value.trim())) { $text.value = ''; clearDraft(); autosize(); return; }
  const text = withFiles($text.value.trim() || 'Have a look at the attached file.');
  const pic = picture();
  if (pic && (curMode() !== 'chat' || state.libChat || state.tl.running || voice.on || (!state.cur && state.draftModel)))
    return toast('Use an idle Chat with the configured model for pictures. End any call first.', { kind: 'error' });
  state.sending = true;
  const submitted = state.cur, draft = $text.value;
  const key = composerKey(), generation = state.gen, files = state.files.slice();
  const sameComposer = () => generation === state.gen && key === composerKey();
  const unchanged = () => draft === $text.value && files.length === state.files.length &&
    files.every((file, i) => file === state.files[i]);
  const feedback = document.createElement('div');
  feedback.className = 'quiet-line';
  feedback.setAttribute('role','status');
  if (submitted && state.tl.running) {
    feedback.textContent = 'Sending…';
    $('compose').prepend(feedback);
  }
  try {
    if (pic) {
      if (!submitted) await placeKnown();
      if (!sameComposer() || !unchanged()) return;
      const task = submitted ? {} : newTask(text);
      const body = { location: task.location, access: task.access, session: submitted || '', text, zone: clientZone(), picture: pic.image };
      // Never let the non-WebCrypto retry cache retain picture data.
      if (!crypto.subtle) throw Object.assign(new Error('Pictures require a secure Raygent origin.'), { unsent: true });
      const out = await admitSend(submitted || 'start', JSON.stringify(body), request_id => {
        if (!sameComposer() || !unchanged()) throw Object.assign(new Error('Draft changed.'), { unsent: true });
        return postPicture({ ...body, request_id });
      });
      if (!sameComposer() || !unchanged()) return;
      $text.value = '';
      clearDraft();
      if (!submitted) {
        if (out.info && !state.sessions.some(x => x.id === out.info.id)) state.sessions.unshift(out.info);
        open(out.session);
      }
    } else if (voice.on && !voice.waiting && !state.tl.running && ['listening','muted','speaking','transcribing'].includes(voice.phase)) {
      if (await said(text)) {
        if (submitted !== state.cur || draft === $text.value) { $text.value = ''; clearDraft(); }
      }
    } else if (!state.cur || state.libChat) {
      // A library-only chat continues as a new chat on the selected runner (no replay: the
      // earlier messages go in as quoted context).
      const prompt = state.libChat ? libraryPrompt(state.libChat.messages, text) : text;
      await placeKnown();
      const out = await startTypedTask(newTask(prompt));
      if (out.info && !state.sessions.some((x) => x.id === out.info.id)) state.sessions.unshift(out.info);
      // A slow start can finish after edits or after switching conversations.
      if (!sameComposer()) { renderSessions(); return; }
      if (unchanged()) { $text.value = ''; clearDraft(); }
      state.draftModel = '';
      open(out.session);
    } else {
      await sendFollowUp(state.cur, text);
      if (!sameComposer() || !unchanged()) return;
      $text.value = '';
      clearDraft();
    }
    autosize();
    renderHead();
  } catch (err) { fail(err.unsent ? err : new Error('Send not confirmed. Check the chat before retrying. ' + err.message)); } finally { feedback.remove(); state.sending = false; }
});

// Preserve one admission ID across ambiguous network errors and reloads.
// No extra copy of the prompt or attachment is written to browser storage.
const pendingSend = new Map();
export const requestID = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('');
function startTypedTask(task) {
  const model = state.draftModel ? { model: state.draftModel } : {};
  return admitSend('start', JSON.stringify(task), id => call('raygent.start', {...task, ...model, zone: clientZone(), request_id:id}));
}

export function sendFollowUp(session, text) {
  return admitSend(session, text, id => call('raygent.prompt', { session, text, zone: clientZone(), request_id:id }));
}

export async function admitSend(session, text, send) {
  const key = 'raygent.send.' + session;
  let saved = pendingSend.get(session);
  let digest = '';
  if (crypto.subtle) {
    const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
    digest = Array.from(new Uint8Array(bytes), n => n.toString(16).padStart(2, '0')).join('');
    try { saved ||= JSON.parse(sessionStorage.getItem(key)); } catch {}
  }
  const id = saved && (digest ? saved.digest === digest : saved.text === text)
    ? saved.id : requestID();
  pendingSend.set(session, { id, digest, text: digest ? '' : text });
  if (digest) try { sessionStorage.setItem(key, JSON.stringify({ id, digest })); } catch {}
  try {
    const result = await send(id);
    clearPendingSend(session);
    return result;
  } catch (err) {
    if (!err?.message?.includes('delivery unconfirmed after interruption')) throw err;
    clearPendingSend(session);
    throw err;
  }
}

function clearPendingSend(session) {
  pendingSend.delete(session);
  try { sessionStorage.removeItem('raygent.send.' + session); } catch {}
}
