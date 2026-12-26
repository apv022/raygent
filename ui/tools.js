// What a tool call was, in one line, and what kind of card shows it. No DOM, no network.
import { ansi } from '/ansi.js';
import { diffStat, editRows, parseDiff, patchFiles } from '/diff.js';

const args = (call) => { try { const a = JSON.parse(call?.arguments || '{}'); return a && typeof a === 'object' ? a : {}; } catch { return {}; } };
const str = (...v) => v.find((x) => typeof x === 'string' && x !== '') ?? '';
const oneLine = (s, n = 160) => { const t = String(s).replace(/\s+/g, ' ').trim(), r = [...t]; return r.length > n ? r.slice(0, n - 1).join('') + '…' : t; };
const host = (u) => { try { return new URL(u).host + (new URL(u).pathname.length > 1 ? new URL(u).pathname : ''); } catch { return u; } };

const READS = new Set(['read', 'list', 'search', 'grep', 'glob', 'find', 'web_search', 'web_read', 'fetch', 'skill_search', 'skill_read', 'history', 'recall', 'current_time', 'sol_actions', 'process_read', 'log_read']);

const VERBS = {
  shell: ['Ran', 'Running'], run: ['Ran', 'Running'], exec: ['Ran', 'Running'],
  read: ['Read', 'Reading'], list: ['Listed', 'Listing'], search: ['Searched', 'Searching'], grep: ['Searched', 'Searching'], glob: ['Searched', 'Searching'], find: ['Searched', 'Searching'],
  write: ['Wrote', 'Writing'], edit: ['Edited', 'Editing'], patch: ['Edited', 'Editing'], apply_patch: ['Edited', 'Editing'],
  fetch: ['Fetched', 'Fetching'], web_read: ['Read', 'Reading'], web_search: ['Searched the web for', 'Searching the web for'],
  sol: ['Ran sol', 'Running sol'], sol_call: ['Used', 'Using'], sol_actions: ['Looked up', 'Looking up'], delegate: ['Delegated', 'Delegating'],
  tasks: ['Tasks', 'Tasks'], calendar: ['Calendar', 'Calendar'], memory: ['Memory', 'Memory'], history: ['Looked through past chats for', 'Looking through past chats for'],
  skill_search: ['Looked for a skill', 'Looking for a skill'], skill_read: ['Read skill', 'Reading skill'], skill_save: ['Saved skill', 'Saving skill'], skill_run: ['Ran skill', 'Running skill'],
  follow_up: ['Schedule', 'Schedule'], coder_task: ['Coder task', 'Coder task'], plan: ['Updated the plan', 'Updating the plan'], current_time: ['Checked the time', 'Checking the time'],
};

/** exitCode finds the exit code a command's result states, or null. */
export function exitCode(result) {
  if (!result) return null;
  if (Number.isInteger(result.exit_code)) return result.exit_code;
  const m = /\[exit(?: code)? (-?\d+)\]\s*$/.exec(result.output || '');
  return m ? +m[1] : null;
}

/**
 * describe turns a tool item of the timeline into its card:
 * {type: shell|diff|read|web|other, reads, verb, title, mono, exit, ms, files?, command?, output}
 */
export function describe(it) {
  const tool = it.call?.tool || '?', a = args(it.call), running = it.status === 'running';
  const file = a.file && typeof a.file === 'object' ? a.file : null; // the project shell's file operations
  const verbs = VERBS[tool] || [tool.replace(/_/g, ' '), tool.replace(/_/g, ' ')];
  const d = { tool, type: 'other', reads: READS.has(tool), verb: verbs[running ? 1 : 0], title: '', mono: true, exit: exitCode(it.result), ms: it.result?.millis || 0, output: it.result ? it.result.output || '' : it.live || '' };
  if (['shell', 'exec'].includes(tool) && !file) {
    d.type = 'shell';
    d.command = str(a.command, a.cmd, a.script);
    d.title = oneLine(d.command);
    d.background = !!(a.background || a.detach);
    if (d.background) d.verb = running ? 'Starting' : 'Started';
  } else if (tool === 'run') {
    d.type = 'shell';
    d.command = str(a.script, a.code, a.command);
    d.title = oneLine(d.command.split('\n').find((l) => l.trim() && !/^\s*(#|import |from )/.test(l)) || d.command);
    d.verb = `${verbs[running ? 1 : 0]} ${a.language === 'sh' ? 'a script' : 'Python'}`;
  } else if (tool === 'edit' || (file && ['preview', 'apply'].includes(file.action)) || tool === 'patch' || tool === 'apply_patch') {
    const e = file || a, patch = str(e.patch, e.diff, tool === 'edit' ? '' : e.input);
    d.type = 'diff';
    if (patch) d.files = /^\*\*\* Begin Patch/m.test(patch) ? patchFiles(patch) : parseDiff(patch);
    else {
      const edits = Array.isArray(e.edits) ? e.edits : [e];
      const rows = edits.flatMap((x, i) => [...(i ? [{ kind: 'hunk', text: '' }] : []), ...editRows(str(x.old, x.old_string, x.oldText), str(x.new, x.new_string, x.newText)).map(({ kind, text }) => ({ kind, text }))]);
      d.files = [{ path: str(e.path, e.file_path, e.file), rows, ...diffStat(rows) }];
    }
    d.verb = file ? (file.action === 'preview' ? 'Previewed' : 'Edited') : verbs[running ? 1 : 0];
    d.title = d.files.map((f) => f.path).filter(Boolean).join(', ') || str(e.path);
    if (file && !file.old && !file.new) d.files = []; // apply names only a revision
  } else if (tool === 'write') {
    const rows = editRows('', str(a.content, a.text)).map((r) => ({ ...r }));
    d.type = 'diff';
    d.title = str(a.path, a.file_path);
    d.files = [{ path: d.title, rows, ...diffStat(rows) }];
  } else if (file || ['read', 'list'].includes(tool)) {
    const e = file || a, from = e.offset ?? e.start, n = e.limit ?? e.count;
    d.type = 'read';
    d.reads = true;
    d.verb = file ? (running ? 'Reading' : 'Read') : verbs[running ? 1 : 0];
    d.title = str(e.path, e.dir, e.file_path) || '.';
    if (from || n) d.range = from && n ? `lines ${from} to ${+from + +n - 1}` : from ? `from line ${from}` : `first ${n} lines`;
  } else if (tool === 'fetch' || tool === 'web_read') {
    d.type = 'web';
    d.title = host(str(a.url));
  } else {
    d.title = oneLine(str(a.query, a.pattern, a.command, a.action, a.name, a.path, a.text, a.objective, a.brief) || '');
    if (tool === 'sol_call' || tool === 'tasks' || tool === 'calendar') d.title = oneLine([str(a.action), str(a.title, a.args?.title, a.args?.path)].filter(Boolean).join(' · '));
    d.mono = !['web_search', 'delegate', 'history', 'plan'].includes(tool);
    if (tool === 'web_search') d.type = 'web';
  }
  if (it.status === 'denied') d.verb = 'Refused';
  if (d.type === 'diff') { d.added = d.files.reduce((n, f) => n + f.added, 0); d.removed = d.files.reduce((n, f) => n + f.removed, 0); }
  return d;
}

/** group folds a run of tool items: consecutive reads become one line, everything else its own. */
export function group(items) {
  const out = [];
  for (const it of items) {
    const reads = it.kind === 'tool' && describe(it).reads && it.status !== 'denied';
    const last = out[out.length - 1];
    if (reads && last?.reads) last.items.push(it);
    else out.push({ reads, items: [it], key: 'g-' + it.key });
  }
  return out;
}

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

/** readsLine says what a group of reads did: "Read 3 files, listed 1 folder". */
export function readsLine(items) {
  const n = { files: 0, folders: 0, pages: 0, searches: 0, other: 0 };
  for (const it of items) {
    const t = it.call.tool;
    n[t === 'list' ? 'folders' : ['web_read', 'fetch'].includes(t) ? 'pages' : /search|grep|glob|find/.test(t) ? 'searches' : describe(it).type === 'read' ? 'files' : 'other']++;
  }
  const parts = [n.files && `read ${plural(n.files, 'file', 'files')}`, n.folders && `listed ${plural(n.folders, 'folder', 'folders')}`, n.searches && `ran ${plural(n.searches, 'search', 'searches')}`,
    n.pages && `read ${plural(n.pages, 'page', 'pages')}`, n.other && `looked up ${plural(n.other, 'thing', 'things')}`].filter(Boolean).join(', ');
  return parts ? parts[0].toUpperCase() + parts.slice(1) : '';
}

/** plainOutput is a result's text for copying: no colour codes, no exit line. */
export const plainOutput = (s) => ansi(String(s || '').replace(/\n?\[exit(?: code)? -?\d+\]\s*$/, '')).text;
