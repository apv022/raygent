// The words of a call: what the caller's short answers mean, where a reply can be read out
// while it is still being written, and how work, approvals and pauses sound. No DOM, no network.
// internal/voice/words.go holds the same rules for the phone's own call; ui/test/speech.json
// is the shared list of examples both must pass.
import { speakable } from '/lib.js';
import { describe } from '/tools.js';

const CONTROLS = {
  stop: ['stop', 'stop it', 'stop that', 'stop there', 'stop now', 'stop working', 'stop the task', 'cancel', 'cancel it', 'cancel that', 'cancel the task', 'abort', 'never mind', 'nevermind', 'forget it'],
  status: ['status', 'whats the status', 'what is the status', 'hows it going', 'how is it going', 'hows that going', 'how is that going', 'how is it coming along', 'hows it coming along',
    'how far are you', 'how far along are you', 'how much is left', 'what are you doing', 'what are you doing now', 'what are you working on', 'whats happening', 'what is happening',
    'where are you at', 'are you done', 'are you done yet', 'is it done', 'is it done yet', 'are you still working', 'are you still there', 'are you there', 'any progress', 'any news'],
  yes: ['yes', 'yeah', 'yep', 'ok', 'okay', 'sure', 'allow', 'allow it', 'approve', 'approve it', 'approved', 'go ahead', 'do it', 'yes do it', 'yes go ahead', 'always allow'],
  no: ['no', 'nope', 'deny', 'deny it', 'dont', 'dont do it', 'dont do that', 'do not', 'do not do that', 'reject', 'reject it', 'refuse', 'no dont', 'no dont do that'],
  continue: ['continue', 'go on', 'keep going', 'carry on', 'resume', 'resume it', 'continue it', 'pick it up again'],
};
const MEANS = new Map(Object.entries(CONTROLS).flatMap(([k, list]) => list.map((w) => [w, k])));

/**
 * spokenControl reads an utterance that is exactly a control: 'stop', 'status', 'yes', 'no',
 * 'continue', or '' for anything else. "Stop the server on port 80" is a request, not a control.
 */
export function spokenControl(text) {
  let w = String(text || '').toLowerCase().replace(/['’]/g, '').replace(/[^a-z0-9]+/g, ' ').trim();
  if (MEANS.has(w)) return MEANS.get(w);
  w = w.replace(/^(?:(?:hey|ok|okay|so|and|please|raygent|just) )+/, '').replace(/(?: (?:please|raygent|now|thanks|thank you|for now))+$/, '');
  return MEANS.get(w) || '';
}

const FENCE = /^[ \t]*(`{3,}|~{3,})/;
const even = (s, mark) => (s.split(mark).length - 1) % 2 === 0;
// Markup that opens in the piece also closes in it.
const closed = (s) => even(s, '`') && even(s, '*') && even(s, '**') && even(s, '~~') && s.split('[').length === s.split(']').length && s.split('(').length === s.split(')').length;

/**
 * sentenceEnd returns how much of a streaming reply can be read out: the index after the last
 * finished sentence or line that no later character can change. Code, tables and artifacts
 * count only when they are complete.
 */
export function sentenceEnd(text, from = 0) {
  let at = from, end = from, table = false;
  while (at < text.length) {
    const nl = text.indexOf('\n', at), whole = nl >= 0, next = whole ? nl + 1 : text.length, line = text.slice(at, whole ? nl : next);
    const fence = FENCE.exec(line);
    if (fence) {
      let i = next, close = false;
      while (i < text.length && !close) {
        const e = text.indexOf('\n', i), l = text.slice(i, e < 0 ? text.length : e).trim();
        if (e < 0) return end;
        close = l.length >= fence[1].length && l.split(fence[1][0]).join('') === '';
        i = e + 1;
      }
      if (!close) return end;
      at = end = i;
      table = false;
      continue;
    }
    if (/^[ \t]*[`~|]/.test(line) && (!whole || /^[ \t]*\|/.test(line))) {
      if (!whole) return end;
      at = next; // the table goes on until another kind of line comes
      table = true;
      continue;
    }
    if (table && (whole || line.trim())) { end = at; table = false; }
    if (whole && (line.trim() === '' || closed(line))) { at = end = next; continue; }
    for (const m of line.matchAll(/[.!?]["'”’)*_]*\s/g)) {
      const stop = m.index + m[0].length, said = line.slice(0, stop);
      if (/^\s*(?:[-*+]\s+)?\d+[.)]\s$/.test(said) || /(?:^|\s)(?:e\.g|i\.e|etc|vs|Mr|Mrs|Ms|Dr|No|approx)\.\s$/.test(said)) continue;
      if (closed(said.replace(/^\s*[*]\s/, ''))) end = at + stop;
    }
    at = next;
  }
  return end;
}

const short = (s, n = 90) => { const t = speakable(String(s || '')).replace(/\s+/g, ' ').trim(), r = [...t]; return r.length > n ? r.slice(0, n).join('').replace(/\s\S*$/, '') + ' and so on' : t; };
const sentence = (s) => { const t = s.trim(); return !t ? '' : t[0].toUpperCase() + t.slice(1) + (/[.!?]$/.test(t) ? '' : '.'); };
const many = (n, one, more) => `${n} ${n === 1 ? one : more}`;

/** spanWords says a length of time: "about 4 minutes". */
export function spanWords(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 45) return 'a few seconds';
  const m = Math.round(s / 60);
  return m < 60 ? `about ${many(Math.max(1, m), 'minute', 'minutes')}` : `about ${many(Math.round(m / 60), 'hour', 'hours')}`;
}

/** waitingFor is the step the running task waits for the owner's answer on, or null. */
export const waitingFor = (tl) => (tl.state === 'confirming' && tl.items.findLast((i) => i.kind === 'confirm' && i.status === 'pending')) || null;

/** approvalWords says what a step waiting for the owner would do and where the answer goes. */
export function approvalWords(confirm) {
  const d = describe({ call: confirm?.call, status: 'ok' }), title = short(d.title);
  const what = d.type === 'shell' ? `run the command ${title}` : d.type === 'diff' ? `change ${title || 'a file'}` : d.type === 'web' ? `open ${title}`
    : `use ${d.tool.replace(/_/g, ' ')}${title ? ' for ' + title : ''}`;
  return `I need your approval first. I want to ${what}. ${confirm?.reason ? sentence(short(confirm.reason, 140)) + ' ' : ''}Allow it on the screen, or say no.`;
}

/**
 * statusWords answers "how is it going" from what the chat has recorded: the plan, its counted
 * progress, the step in hand and the commands still running. No model is asked.
 */
export function statusWords(tl, now = Date.now()) {
  const plan = tl.plan, b = plan?.batch, items = (plan?.items || []).filter((i) => i.status !== 'dropped'), out = [];
  const wait = waitingFor(tl), procs = tl.liveProcs?.() || [];
  if (wait) return approvalWords(wait.confirm);
  const paused = tl.state === 'paused';
  if (paused) out.push(plan?.blocker ? `It is paused. ${sentence(short(plan.blocker, 140))}` : 'It is paused, and everything so far is saved.');
  else if (tl.running) out.push(tl.started ? `Still working, for ${spanWords(now - Date.parse(tl.started))} now.` : 'Still working.');
  else out.push('That work is finished.');
  if (b?.total) out.push(`${b.done} of ${b.total} are done${b.failed ? `, ${b.failed} failed` : ''}${b.skipped ? `, ${b.skipped} skipped` : ''}.`);
  else if (items.length) out.push(`${items.filter((i) => i.status === 'done').length} of ${many(items.length, 'step', 'steps')} are done.`);
  const at = items.find((i) => i.status === 'active');
  if (at && (tl.running || paused)) out.push(`The current step is: ${sentence(short(at.text))}`);
  const tool = tl.running && tl.items.findLast((i) => i.kind === 'tool' && i.status === 'running');
  if (tool) { const d = describe(tool); out.push(sentence(`Right now I am ${d.type === 'shell' ? 'running ' + (short(d.title, 60) || 'a command') : short(`${d.verb[0].toLowerCase()}${d.verb.slice(1)} ${d.title}`, 60)}`)); }
  if (procs.length) out.push(procs.length === 1 ? `One command runs in the background, ${short(procs[0].command, 60)}.` : `${procs.length} commands run in the background.`);
  if (paused) out.push('Say continue and I will go on.');
  return out.join(' ');
}

/** endWords says how a task ended when that is more than its answer: stopped, blocked, part done. */
export function endWords(ev, plan, read) {
  const note = read ? '' : speakable(ev.text || '', 500);
  if (ev.type === 'error') return ev.outcome === 'canceled' ? 'That was stopped.' : sentence(`That stopped with an error. ${short(ev.text, 240)}`);
  const b = plan?.batch, items = (plan?.items || []).filter((i) => i.status !== 'dropped'), left = items.filter((i) => i.status !== 'done').length;
  switch (ev.outcome) {
    case 'paused': return sentence(`I had to pause. ${note || short(plan?.blocker, 200) || 'Everything so far is saved.'}`) + (/say continue/i.test(note) ? '' : ' Say continue and I will go on.');
    case 'blocked': return `${note} I am blocked${plan?.blocker ? '. ' + sentence(short(plan.blocker, 200)) : ' and need something from you.'}`.trim();
    case 'partial': return `${note} ${b?.total ? `${b.done} of ${b.total} are done.` : left ? `${many(left, 'step is', 'steps are')} still open.` : 'Some of it is still open.'}`.trim();
    default: return note;
  }
}
