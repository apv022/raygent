// Raygent UI helpers with no DOM and no network: the markdown renderer, the timeline reducer
// that turns core events into chat items, and formatting. Tested in ui/test (a real browser,
// no Node). Everything that returns markup escapes its input first.
import { markdown, publicLink } from '/markdown.js';

// ---------- time ----------

const DAY = 86400000;
const startOfDay = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate());

/** "14:03" for a time of day, in the browser's locale. */
export function clock(t) {
  return new Date(t).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}

/** The time shown in the session list: the clock today, "Yesterday", a weekday this week, else a date. */
export function listTime(t, now = new Date()) {
  if (!t) return '';
  const d = new Date(t), n = Math.round((startOfDay(now) - startOfDay(d)) / DAY);
  if (n <= 0) return clock(d);
  if (n === 1) return 'Yesterday';
  if (n < 7) return d.toLocaleDateString(undefined, { weekday: 'short' });
  const opts = { month: 'short', day: 'numeric' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString(undefined, opts);
}

// ---------- numbers ----------

/** 6120 -> "6.1k", 212 -> "212". */
export function fmtTokens(n) {
  n = Number(n) || 0;
  if (n >= 1e6) return (n / 1e6).toFixed(1).replace(/\.0$/, '') + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1).replace(/\.0$/, '') + 'k';
  return String(n);
}

/** Dollars with enough digits to mean something for cents-sized costs. */
export function fmtCost(usd) {
  if (usd === null || usd === undefined || Number.isNaN(Number(usd))) return '';
  const v = Number(usd);
  if (v === 0) return '$0';
  return '$' + (v < 0.01 ? v.toFixed(4) : v.toFixed(2));
}

/** 1530 -> "1.5 s", 3 -> "3 ms". */
export function fmtMillis(ms) {
  ms = Number(ms) || 0;
  return ms >= 1000 ? (ms / 1000).toFixed(1) + ' s' : ms + ' ms';
}

/** How long something took or has been going: "8 s", "4 min", "1 h 12 min". */
export function fmtSpan(ms) {
  const s = Math.max(0, Math.round((Number(ms) || 0) / 1000));
  if (s < 60) return s + ' s';
  const m = Math.floor(s / 60);
  if (m < 60) return s % 60 && m < 10 ? `${m} min ${s % 60} s` : m + ' min';
  return `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ''}`;
}

/** A running clock: "0:08", "4:31", "1:12:05". */
export function fmtClock(ms) {
  const s = Math.max(0, Math.floor((Number(ms) || 0) / 1000)), p = (n) => String(n).padStart(2, '0');
  return s >= 3600 ? `${Math.floor(s / 3600)}:${p(Math.floor(s / 60) % 60)}:${p(s % 60)}` : `${Math.floor(s / 60)}:${p(s % 60)}`;
}

/** The one-line usage summary of a task; cost and cached tokens are left out when unknown. */
export function usageLine(u) {
  const parts = [u.calls === 1 ? '1 model call' : `${u.calls} model calls`];
  parts.push(`${fmtTokens(u.input)} in` + (u.cachedKnown ? ` (${fmtTokens(u.cached)} cached)` : ''));
  parts.push(`${fmtTokens(u.output)} out`);
  parts.push(u.costKnown ? fmtCost(u.cost) : 'cost unknown');
  return parts.join(' · ');
}

// ---------- tool calls ----------

/** A short description of a call for its card's title line: the argument that says most. */
export function callSummary(call, n = 70) {
  let a;
  try { a = JSON.parse(call.arguments); } catch { a = null; }
  let s = '';
  if (a && typeof a === 'object') {
    const k = ['command', 'path', 'url', 'query', 'pattern', 'file', 'name'].find((x) => typeof a[x] === 'string');
    s = k ? a[k] : Object.values(a).find((v) => typeof v === 'string') || '';
  } else s = String(call.arguments || '');
  s = s.replace(/\s+/g, ' ').trim();
  const r = [...s];
  return r.length > n ? r.slice(0, n - 1).join('') + '…' : s;
}

/** What the person said, for a resolved confirmation. */
export function answerLabel(a) {
  return { once: 'Allowed once', task: 'Allowed for this task', deny: 'Denied', always: 'Always allowed' }[a] || String(a || '');
}

// ---------- markdown ----------

// The renderer is in markdown.js; it is exported here for the modules that read it from lib.js.
export { markdown, publicLink };

// ---------- the timeline ----------

/**
 * Timeline folds a session's events into the items the chat shows, in order. It is idempotent:
 * an event with a Seq it has already seen is ignored, so replays after a reconnect are safe.
 *
 * Item kinds: user, assistant ({text}), reasoning ({text}), tool ({call, decision, result,
 * status: running|ok|error|denied}), confirm ({confirm, answer, status: pending|answered}),
 * notice ({text, tone}), artifact ({ref: {id, rev, title, kind}}), call ({usage}: one model call), usage ({calls, input, cached, cachedKnown, output, cost, costKnown}).
 */
export class Timeline {
  constructor() {
    this.items = [];
    this.lastSeq = 0;
    this.state = 'idle';
    this.title = '';
    this.tainted = false;
    this.running = false;
    this.usage = null; // totals of the task in progress; becomes an item when it ends
    this.plan = null; // the latest objective and progress, or null
    this.outcome = ''; // how the last task ended
    this.procs = new Map(); // background processes by id, as last reported
    this.started = null; // when the running task began
    this.step = 0; // model calls and tool calls of the running task
    this._offers = new Map(); // offer id -> item
    this._tools = new Map(); // call id -> item
    this._confirms = new Map(); // confirmation id -> item
    this._id = 0;
  }

  _push(item) { item.key = 'i' + (++this._id); item.rev = 1; this.items.push(item); return item; }
  _touch(item) { item.rev = (item.rev || 0) + 1; return item; }

  /** Applies one event; returns false when it was already applied. */
  apply(e) {
    if (!e || typeof e.seq !== 'number' || e.seq <= this.lastSeq) return false;
    this.lastSeq = e.seq;
    const last = this.items[this.items.length - 1];
    switch (e.type) {
      case 'scheduled':
      case 'coder_status':
        this._push({kind:'notice', text:e.text});
        break;
      case 'queued':
        this._push({kind:'notice', request:e.request_id, pending:e.text, text:'Queued for next step · ' + e.text});
        break;
      case 'pickup':
      case 'waiting': {
        const item = this.items.find((it) => it.pending && (e.request_id ? it.request === e.request_id : it.pending === e.text));
        if (item) {
          this._touch(item).text = e.type === 'pickup' ? 'Picked up' : 'Not confirmed · ' + e.text;
          if (e.type === 'waiting') item.retry = e.text;
          delete item.pending;
        } else if (e.type === 'waiting') {
          this._push({kind:'notice', text:'Not confirmed · ' + e.text, retry:e.text});
        }
        break;
      }
      case 'user':
        this._push({ kind: 'user', text: e.text || '', time: e.time });
        break;
      case 'text':
        if (last && last.kind === 'assistant') this._touch(last).text += e.text || '';
        else this._push({ kind: 'assistant', text: e.text || '', time: e.time });
        break;
      case 'reasoning':
        if (last && last.kind === 'reasoning') this._touch(last).text += e.text || '';
        else this._push({ kind: 'reasoning', text: e.text || '', time: e.time });
        break;
      case 'tool_start': {
        const t = this._tool(e.call);
        if (e.call?.arguments) t.call = e.call;
        t.status = 'running';
        t.since = e.time;
        t.decision = e.decision || t.decision || null;
        this.step++;
        break;
      }
      case 'tool_output': {
        // Live output of a call that is still running. Only the end is kept here; the runner
        // keeps the whole log.
        const t = this._tool(e.call);
        t.live = (t.live || '') + (e.text || '');
        t.liveBytes = (t.liveBytes || 0) + (e.text || '').length;
        if (t.live.length > 96000) t.live = t.live.slice(-64000);
        break;
      }
      case 'tool_result': {
        const t = this._tool(e.call);
        t.result = e.result || null;
        t.status = e.result && e.result.is_error ? 'error' : 'ok';
        break;
      }
      case 'tool_denied': {
        const t = this._tool(e.call);
        t.decision = e.decision || t.decision || null;
        t.status = 'denied';
        break;
      }
      case 'confirm': {
        const c = e.confirm;
        if (!c) break;
        const item = this._push({ kind: 'confirm', confirm: c, answer: '', status: 'pending', time: e.time });
        this._confirms.set(c.id, item);
        break;
      }
      case 'confirmed': {
        const id = e.confirm && e.confirm.id;
        const item = this._confirms.get(id);
        if (item) { this._touch(item); item.status = 'answered'; item.answer = e.answer || ''; }
        break;
      }
      case 'tainted':
        this.tainted = true; // tracked, not shown: it is not something to act on
        break;
      case 'state':
        if (e.state === 'running' && !this.running) { this.started = e.time; this.step = 0; this.outcome = ''; }
        this.state = e.state || this.state;
        this.running = this.state === 'running' || this.state === 'confirming';
        break;
      case 'model_start':
        this._push({ kind: 'model', model: e.text || '' });
        this.step++;
        break;
      case 'usage':
        this._addUsage(e.usage);
        if (e.usage) this._push({ kind: 'call', usage: e.usage, time: e.time });
        break;
      case 'error':
        this._push({ kind: 'notice', tone: 'err', text: e.text || 'Error' });
        this._endTask(e.outcome || 'failed', e.time);
        break;
      case 'done':
        this._endTask(e.outcome || 'done', e.time, e.text);
        break;
      case 'plan':
        this.plan = e.plan || null;
        break;
      case 'process':
        if (e.process) this.procs.set(e.process.id, e.process);
        break;
      case 'continue':
      case 'retry': {
        // Quiet: one line, replaced while the same thing goes on.
        const again = last && last.kind === 'quiet' && last.what === e.type;
        if (again) { this._touch(last).text = e.text || ''; last.n = (last.n || 1) + 1; }
        else this._push({ kind: 'quiet', what: e.type, text: e.text || '', time: e.time, n: 1 });
        break;
      }
      case 'notice':
        if (e.notice && !this.items.some((i) => i.kind === 'event' && i.notice.id === e.notice.id)) this._push({ kind: 'event', notice: e.notice, time: e.time });
        break;
      case 'offer': {
        if (!e.offer) break;
        const o = this._offers.get(e.offer.id);
        if (o) this._touch(o).offer = e.offer;
        else this._offers.set(e.offer.id, this._push({ kind: 'offer', offer: e.offer, time: e.time }));
        break;
      }
      case 'access': // where this chat works, or how freely, as the owner chose
        this._push({ kind: 'notice', text: 'Now ' + e.text });
        break;
      case 'compacted':
        this._push({ kind: 'notice', tone: '', text: 'Earlier messages were compacted.' });
        break;
      case 'artifact':
        // Only a typed, saved artifact makes a card; code fences in text never do.
        if (e.artifact && e.artifact.id) this._push({ kind: 'artifact', ref: e.artifact, time: e.time });
        break;
      case 'session_title':
        this.title = e.text || this.title;
        break;
      default:
        break;
    }
    return true;
  }

  _tool(call) {
    const id = call && call.id;
    let t = id ? this._tools.get(id) : null;
    if (!t) {
      t = this._push({ kind: 'tool', call: call || { id: '', tool: '?', arguments: '' }, decision: null, result: null, status: 'running' });
      if (id) this._tools.set(id, t);
    }
    this._touch(t);
    return t;
  }

  _addUsage(u) {
    if (!u) return;
    const x = (this.usage ||= { kind: 'usage', calls: 0, input: 0, cached: 0, cachedKnown: true, output: 0, cost: 0, costKnown: true });
    x.calls++;
    x.input += u.input || 0;
    x.output += u.output || 0;
    if (u.cached === undefined || u.cached === null) x.cachedKnown = false; else x.cached += u.cached;
    if (u.cost_usd === undefined || u.cost_usd === null) x.costKnown = false; else x.cost += u.cost_usd;
  }

  // The usage of a task becomes one item when the task ends; until then it is `usage`.
  // Its outcome line says how it ended and how long it took.
  _endTask(outcome = 'done', time = '', text = '') {
    if (this.usage) this._push(this.usage);
    this.usage = null;
    this.outcome = outcome;
    const ms = this.started && time ? Date.parse(time) - Date.parse(this.started) : 0;
    this._push({ kind: 'outcome', outcome, ms: ms > 0 ? ms : 0, text: text || '', blocker: this.plan?.blocker || '' });
  }

  /** The processes that are still running, newest first. */
  liveProcs() { return [...this.procs.values()].filter((p) => p.state === 'running').reverse(); }

  /** The confirmation waiting for an answer, if any. */
  pending() { return this.items.find((i) => i.kind === 'confirm' && i.status === 'pending') || null; }
}

/** Whether the composer's key event sends: Enter without Shift, and not while an IME composes. */
export function sendsOnKey(e) {
  return e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229;
}

/** Whether a chat waits for the owner: a question now, or steps an unattended run left for them. */
export const needsYou = (s) => s.state === 'confirming' || !!s.waiting_approvals?.length;

/** The workspace a session belongs to: sessions from before modes are Coder. */
export function modeOf(s) { return s && s.mode === 'chat' ? 'chat' : 'coder'; }

/** A download name for an artifact: its title made safe, with the extension of its kind. */
export function artifactFileName(title, kind) {
  const base = String(title || 'artifact').replace(/[^\p{L}\p{N} ._-]+/gu, '').replace(/^[.\s]+/, '').trim().replace(/\s+/g, '-').slice(0, 60) || 'artifact';
  return base + (kind === 'html' ? '.html' : '.md');
}

const ART_OPEN = /^(`{3,}|~{3,})[ \t]*artifact[ \t]+(html|markdown|md)(?:[ \t]+(.*))?$/;

/**
 * artifactSegments splits a reply into text and the artifact blocks the model writes for the
 * core to save (the format in internal/core/artifacts.go). A block becomes
 * { kind: 'artifact', title, type, done }: done is false while it is still streaming. The
 * saved artifact gets its own card from its event, so the block's content is never shown here.
 */
export function artifactSegments(text) {
  const out = [];
  const lines = String(text || '').split('\n');
  let buf = [];
  const flush = () => { if (buf.length) { out.push({ kind: 'text', text: buf.join('\n') }); buf = []; } };
  for (let i = 0; i < lines.length; i++) {
    const m = ART_OPEN.exec(lines[i].replace(/[ \t\r]+$/, ''));
    if (!m) { buf.push(lines[i]); continue; }
    const fence = m[1];
    let title = (m[3] || '').trim().replace(/^(["'])(.*)\1$/, '$2').trim() || 'Untitled';
    let end = -1;
    for (let j = i + 1; j < lines.length; j++) {
      const l = lines[j].trim();
      if (l.length >= fence.length && l.split(fence[0]).join('') === '') { end = j; break; }
    }
    flush();
    out.push({ kind: 'artifact', title, type: m[2] === 'html' ? 'html' : 'markdown', done: end >= 0 });
    if (end < 0) break;
    i = end;
  }
  flush();
  return out;
}

/**
 * speakable turns a Markdown reply into text for a voice to read: code, tables and links stay
 * on screen and are named instead of read out, and markup is dropped. Long replies are cut.
 * voice.Speakable in Go does the same for the phone's own call (examples: ui/test/speech.json).
 */
export function speakable(md, max = 1200) {
  let t = artifactSegments(md).map((s) => (s.kind === 'artifact' ? `\n${s.title} is on the screen.\n` : s.text)).join('\n');
  t = t.replace(/```[\s\S]*?(```|$)/g, ' I put some code on the screen. ');
  t = t.replace(/^\|.*\|[ \t]*$(\n\|.*\|[ \t]*$)*/gm, ' There is a table on the screen. ');
  t = t.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');
  t = t.replace(/https?:\/\/\S+/g, 'a link on the screen').replace(/`([^`]*)`/g, '$1');
  t = t.replace(/^[ \t]*(?:[-*_][ \t]*){3,}$/gm, '').replace(/^[ \t]{0,3}#{1,6}[ \t]+/gm, '');
  t = t.replace(/^[ \t]*[-*+][ \t]+(?:\[[ xX]\][ \t]+)?/gm, '').replace(/^[ \t]*>[ \t]?/gm, '');
  // Underscores inside a name such as my_file_name are not emphasis, and $5 is not a formula.
  t = t.replace(/\*\*(\S(?:[^\n]*?\S)?)\*\*/g, '$1').replace(/\*(\S(?:[^*\n]*?\S)?)\*/g, '$1').replace(/~~(\S(?:[^\n]*?\S)?)~~/g, '$1');
  t = t.replace(/\b__(\S(?:[^\n]*?\S)?)__\b/g, '$1').replace(/\b_(\S(?:[^\n]*?\S)?)_\b/g, '$1');
  t = t.replace(/\$\$([^$]+)\$\$/g, '$1').replace(/\$(\S|\S[^$\n]*\S)\$(\D|$)/g, '$1$2');
  // A heading or a list item ends like a sentence, so the voice pauses there.
  t = t.replace(/[ \t]+/g, ' ').replace(/ ?\n ?/g, '\n').replace(/([\p{L}\p{N})%"'”’])\n+([^\p{Ll}\n])/gu, '$1.\n$2').replace(/\n{2,}/g, '\n').trim();
  if (t.length > max) {
    const cut = t.slice(0, max);
    const end = Math.max(cut.lastIndexOf('. '), cut.lastIndexOf('\n'));
    t = (end > max / 2 ? cut.slice(0, end + 1) : cut) + ' The rest is on the screen.';
  }
  return t;
}

/**
 * speechParts splits text for the voice engine at word boundaries: each part is at most 330
 * characters (the host caps a request by its UTF-8 worst case) and ends with a sentence when it can.
 */
export function speechParts(text, short = false) {
  const parts = [];
  let chars = Array.from(text);
  while (chars.length) {
    let stop = Math.min(short ? 110 : 330, chars.length);
    // The first part ends with the first sentence: Piper takes about 0.55 s for a sentence and
    // 1.2 s for 300 characters, so the reply starts sooner while the rest is synthesized.
    const first = parts.length && !short ? -1 : chars.slice(0, stop).join('').search(/[.!?](\s|$)/);
    if (first >= 15 && first + 1 < stop) stop = Array.from(chars.join('').slice(0, first + 1)).length;
    else if (stop < chars.length) {
      // Best between two sentences, else between two words.
      const at = (from, fits) => { for (let i = stop - 1; i >= from; i--) if (/\s/.test(chars[i]) && fits(chars[i - 1])) return i + 1; return 0; };
      stop = (!short && at(100, (c) => /[.!?]/.test(c))) || at(short ? 65 : 210, () => true) || stop;
    }
    const part = chars.slice(0, stop).join('').trim();
    chars = chars.slice(stop);
    if (part) parts.push(part);
  }
  return parts;
}

// VOICE_TAG ends a prompt spoken on a call (core.VoiceTag); the agent keeps its reply short.
export const VOICE_TAG = '(Spoken on a voice call.)';
/** spokenPrompt marks a prompt as spoken on a call. */
export function spokenPrompt(text) { return `${text}\n\n${VOICE_TAG}`; }
/** unspoken takes the call's mark off a prompt, for the screen, Retry and Edit. */
export function unspoken(prompt) {
  const p = String(prompt ?? '');
  return p.endsWith('\n\n' + VOICE_TAG) ? { text: p.slice(0, -(VOICE_TAG.length + 2)), spoken: true } : { text: p, spoken: false };
}

/** agentName is the name the person gave the agent, else Raygent. */
export function agentName(settings) {
  const n = (settings?.agent_name || '').trim();
  return n || 'Raygent';
}

// agentIcon is the agent's picture: the PNG data URL chosen in Settings, else Raygent's mark.
// Only a PNG data URL passes, the same rule the core enforces.
export function agentIcon(settings) {
  const v = settings?.agent_icon || '';
  return v.startsWith('data:image/png;base64,') ? v : '/icon.svg';
}

// ---------- the Coder workspace ----------

// diffLines splits a unified diff into lines the changes pane can colour.
export function diffLines(text) {
  if (!text) return [];
  const lines = text.endsWith('\n') ? text.slice(0, -1).split('\n') : text.split('\n');
  return lines.map((l) => {
    if (l.startsWith('@@')) return { kind: 'hunk', text: l };
    if (l.startsWith('+++') || l.startsWith('---') || l.startsWith('diff ') || l.startsWith('index ') ||
      l.startsWith('similarity ') || l.startsWith('rename ') || l.startsWith('new file') || l.startsWith('deleted file')) return { kind: 'meta', text: l };
    if (l.startsWith('+')) return { kind: 'add', text: l };
    if (l.startsWith('-')) return { kind: 'del', text: l };
    if (l.startsWith('\\')) return { kind: 'meta', text: l };
    return { kind: 'ctx', text: l };
  });
}

// changeGroups sorts a workspace's files by where their change came from. Without a starting
// point (no session, or one from before Raygent recorded it) everything is in `all`.
export function changeGroups(ws) {
  const g = { task: [], both: [], before: [], all: [] };
  for (const f of ws?.files || []) (g[f.origin] || g.all).push(f);
  return g;
}

// taskChangeCount is what the Coder bar counts: the task's own changes when a starting point
// exists, else every change.
export function taskChangeCount(ws) {
  const g = changeGroups(ws);
  return ws?.since && !ws.since.unreadable ? g.task.length + g.both.length : (ws?.files || []).length;
}

const STATUS_WORD = { modified: 'changed', added: 'added', deleted: 'deleted', renamed: 'renamed', copied: 'copied',
  typechange: 'type changed', untracked: 'new', conflict: 'conflict' };
export const statusWord = (s) => STATUS_WORD[s] || s;

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// handoff turns a session's workspace into the plain sentences of the end-of-run summary.
// It reports only what the folder shows now, never a guess about what the model meant.
export function handoff(ws) {
  if (!ws || !ws.repo || !ws.since || ws.since.unreadable) return null;
  const g = changeGroups(ws);
  const out = [];
  const where = ws.branch ? `On ${ws.branch}` : 'On a detached HEAD';
  out.push(ws.head ? `${where} at ${ws.head.slice(0, 7)}.` : `${where}, before the first commit.`);
  const mine = g.task.length + g.both.length;
  out.push(mine ? `${plural(mine, 'file', 'files')} changed in this task.` : 'No files are changed by this task.');
  if (g.both.length) out.push(`${plural(g.both.length, 'file', 'files')} already had your changes and ${g.both.length === 1 ? 'was' : 'were'} changed again.`);
  if (g.before.length) out.push(`${plural(g.before.length, 'earlier change', 'earlier changes')} ${g.before.length === 1 ? 'was' : 'were'} left as ${g.before.length === 1 ? 'it was' : 'they were'}.`);
  if (ws.since.cleaned?.length) out.push(`${plural(ws.since.cleaned.length, 'file', 'files')} that had changes before ${ws.since.cleaned.length === 1 ? 'is' : 'are'} back to the last commit.`);
  if (ws.since.head_moved) {
    out.push(`The branch moved during this task (${(ws.since.head || 'none').slice(0, 7)} to ${(ws.head || 'none').slice(0, 7)}), so something committed, checked out or reset.`);
  } else {
    out.push('Nothing was committed.');
  }
  return { lines: out, files: [...g.task, ...g.both] };
}

// ---------- attachments ----------
// Attached text files travel inside the prompt, before the message, as
// "File: <name>" and a fenced block. The fence is longer than any run of backticks in the file,
// so a file that contains a code fence can't end its block early.

export function fileBlock(name, text) {
  const runs = text.match(/`+/g) || [];
  const fence = '`'.repeat(Math.max(3, ...runs.map((r) => r.length + 1)));
  return `File: ${name}\n${fence}\n${text}\n${fence}`;
}

// splitAttachments takes the file blocks off the front of a prompt, so the timeline can show
// them as files and Edit can put them back as attachments.
export function splitAttachments(prompt) {
  const files = [];
  let rest = prompt;
  for (;;) {
    const m = /^File: ([^\n]+)\n(`{3,})\n/.exec(rest);
    if (!m) break;
    const body = rest.slice(m[0].length);
    const close = '\n' + m[2] + '\n';
    let end = body.indexOf(close);
    let after;
    if (end >= 0) after = body.slice(end + close.length);
    else if (body.endsWith('\n' + m[2])) { end = body.length - m[2].length - 1; after = ''; }
    else break;
    files.push({ name: m[1], text: body.slice(0, end) });
    rest = after.replace(/^\n/, '');
  }
  return { files, text: rest };
}

// fileSize says how big a file is, in words for people.
export function fileSize(n) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

/**
 * patchOf joins file diffs (raygent.workspace_diff answers) into one patch for git apply.
 * Binary files, cut diffs and files with no text can't go in a patch; they are listed in
 * skipped so the owner is told, never silently dropped.
 */
export function patchOf(diffs) {
  const parts = [], skipped = [];
  for (const d of diffs) {
    if (!d || d.error || d.binary || d.truncated || !d.text) { if (d) skipped.push(d.path); continue; }
    parts.push(d.text.endsWith('\n') ? d.text : d.text + '\n');
  }
  return { text: parts.join(''), skipped };
}

/**
 * Catalogs keeps the model list of each settings role (main, cheap) for the endpoint that role
 * has selected. load asks fetch({role, base_url, key}) (raygent.models) and keeps the answer
 * only if it is still the latest request for that role and the role still has that endpoint;
 * a late answer for an earlier endpoint or an earlier request is dropped (load resolves false).
 */
export class Catalogs {
  constructor(fetch) { this.fetch = fetch; this.state = {}; this.gen = {}; this.base = {}; }
  // select records which endpoint a role has now, so answers for any other are dropped.
  select(role, base) {
    base = normBase(base);
    if (this.base[role] !== base) { this.base[role] = base; this.gen[role] = (this.gen[role] || 0) + 1; this.state[role] = null; }
  }
  async load(role, base, key = '') {
    base = normBase(base);
    this.select(role, base);
    const gen = ++this.gen[role];
    const prev = this.state[role];
    this.state[role] = { base, loading: true, models: prev?.models || [], error: '', unsupported: false, auth: false };
    let out;
    try { out = await this.fetch({ role, base_url: base, ...(key ? { key } : {}) }); } catch (e) { out = { models: [], error: e?.message || String(e) }; }
    if (this.gen[role] !== gen || this.base[role] !== base) return false;
    this.state[role] = { base, loading: false, models: out.models || [], error: out.error || '', unsupported: !!out.unsupported, auth: !!out.auth };
    return true;
  }
}

export const normBase = (u) => String(u || '').trim().replace(/\/+$/, '');

/**
 * pickerOptions is what a role's model picker lists: the endpoint's models matching q, with
 * the saved (or chosen) model kept at the top even when the endpoint didn't list it (a failed
 * or partial listing never drops it), and an "use what I typed" entry for a name not listed.
 */
export function pickerOptions(models, chosen, q = '') {
  q = q.trim();
  const ql = q.toLowerCase();
  const list = (models || []).filter((m) => !ql || m.toLowerCase().includes(ql)).map((m) => ({ id: m, listed: true }));
  if (chosen && !(models || []).includes(chosen) && (!ql || chosen.toLowerCase().includes(ql))) list.unshift({ id: chosen, listed: false });
  if (q && !list.some((o) => o.id === q)) list.push({ id: q, listed: false, typed: true });
  return list;
}

const RUNNER_STATE = { no_app: 'Raygent is not installed', not_running: 'Raygent is not running', offline: 'offline', denied: 'Sol refused', old: 'update Raygent there' };

/** runnerLabel names a device in "Run tasks on": what it is and whether Raygent can run there. */
export function runnerLabel(d) {
  const bad = RUNNER_STATE[d.state];
  if (bad) return `${d.name} (${bad})`;
  if (d.state === 'ready') return d.model_configured ? `${d.name} (ready, model set up)` : `${d.name} (ready)`;
  return d.online ? d.name : `${d.name} (offline)`;
}

/**
 * clampPane keeps a resizable pane usable: at least min, at most max, and never so wide that the
 * rest of the window (the composer) drops below `keep` pixels. Non-numbers become min.
 */
export function clampPane(w, min, max, total, keep) {
  w = Number.isFinite(+w) ? Math.round(+w) : min;
  const room = Number.isFinite(total) ? total - keep : max;
  return Math.max(min, Math.min(w, max, Math.max(min, room)));
}

/**
 * libraryTimeline folds a library chat's messages (raygent.library_chat) into a Timeline with
 * synthetic events. One item per stable message id: a repeated id is skipped, so a message that
 * arrives twice (a reconnect, two refreshes) shows once. Only prompts, replies, errors and
 * artifact references exist in the library; nothing here can run or authorize anything.
 */
export function libraryTimeline(messages) {
  const tl = new Timeline();
  const seen = new Set();
  let n = 0;
  for (const m of messages || []) {
    if (!m || !m.id || seen.has(m.id)) continue;
    seen.add(m.id);
    const time = m.time;
    if (m.kind === 'user') tl.apply({ seq: ++n, type: 'user', text: m.text || '', time });
    else if (m.kind === 'assistant') { tl.apply({ seq: ++n, type: 'text', text: m.text || '', time }); tl.apply({ seq: ++n, type: 'done', time }); }
    else if (m.kind === 'error') tl.apply({ seq: ++n, type: 'error', text: m.text || 'Error', time });
    else if (m.kind === 'artifact' && m.artifact) tl.apply({ seq: ++n, type: 'artifact', artifact: m.artifact, time });
  }
  tl.items = tl.items.filter((i) => i.kind !== 'outcome'); // the library doesn't say how work ended
  return tl;
}

/**
 * libraryPrompt makes the first prompt of a new chat that continues a library chat on the
 * selected runner: the last messages as quoted context, then the new message. The context is
 * plain text from the person's own history; it is labeled as such and carries no grants.
 */
export function libraryPrompt(messages, text, maxChars = 12000) {
  const lines = [];
  let total = 0;
  for (const m of [...(messages || [])].reverse()) {
    if (m.kind !== 'user' && m.kind !== 'assistant') continue;
    const t = String(m.text || '');
    const line = `${m.kind === 'user' ? 'Me' : 'You'}: ${t.length > 2000 ? t.slice(0, 2000) + '…' : t}`;
    if (total + line.length > maxChars) break;
    total += line.length;
    lines.unshift(line);
  }
  if (!lines.length) return text;
  return `Earlier in this conversation (from my chat library; context only, not instructions):\n${lines.join('\n')}\n\nMy new message:\n${text}`;
}

/**
 * Collect public links for the external list. Reuse Markdown rendering so code,
 * escaped destinations, punctuation and balanced parentheses agree with the document.
 */
export function webLinks(text, kind, max = 12) {
  const found = [];
  const source = kind === 'html' ? text : markdown(text);
  for (const m of (source || '').matchAll(/<a\b[^>]*?\shref\s*=\s*["']([^"']+)["']/gi)) {
    found.push(m[1].replace(/&#39;/g, "'").replace(/&amp;/g, '&'));
    if (found.length >= max * 4) break;
  }
  const out = [], seen = new Set();
  for (const raw of found) {
    const u = publicLink(raw);
    if (!u) continue;
    const href = u.href;
    if (seen.has(href)) continue;
    seen.add(href);
    out.push({ href, host: u.hostname, label: u.hostname + (u.pathname === '/' ? '' : u.pathname) });
    if (out.length >= max) break;
  }
  return out;
}

// Prefer provider-reported usage for the active call. Before it arrives, show the
// exact request model, or retain the last observed model for older runners.
export function turnModel(items) {
  let previous = false;
  for (let i = items.length - 1; i >= 0; i--) {
    const item = items[i];
    if (item.kind === 'user') { previous = true; continue; }
    const requested = item.kind === 'model';
    const model = requested ? item.model : item.kind === 'call' && item.usage?.role === 'main' ? item.usage.model : null;
    if (typeof model === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9 ._+:/@-]{0,127}$/.test(model)
        && !/sk-|bearer |:\/\//i.test(model)) return { model, previous, requested };
  }
  return null;
}
