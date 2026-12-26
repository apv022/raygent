// Diffs: a unified diff read into numbered rows, and the rows of an edit made from its old and
// new text. diffHTML draws either with line numbers and add/remove colours. All text is escaped.
import { esc } from '/sol.js';

/** parseDiff reads a unified diff: [{path, from, added, removed, rows}] with rows {kind, a, b, text}. */
export function parseDiff(text) {
  const files = [];
  let f = null, a = 0, b = 0, left = 0, right = 0;
  const file = () => { f = { path: '', from: '', added: 0, removed: 0, rows: [] }; files.push(f); left = right = 0; };
  const lines = String(text || '').replace(/\n$/, '').split('\n');
  for (const l of lines) {
    const inHunk = left > 0 || right > 0;
    if (!inHunk && l.startsWith('diff --git ')) { file(); f.path = / b\/(.*)$/.exec(l)?.[1] || ''; continue; }
    if (!inHunk && l.startsWith('--- ')) { if (!f || f.rows.length) file(); f.from = strip(l.slice(4)); continue; }
    if (!inHunk && l.startsWith('+++ ')) { if (!f) file(); const p = strip(l.slice(4)); if (p !== '/dev/null') f.path = p; else f.path ||= f.from; continue; }
    const h = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@ ?(.*)$/.exec(l);
    if (h) {
      if (!f) file();
      a = +h[1]; b = +h[3]; left = h[2] === undefined ? 1 : +h[2]; right = h[4] === undefined ? 1 : +h[4];
      f.rows.push({ kind: 'hunk', text: h[5] || '' });
      continue;
    }
    if (!f || (!inHunk && !f.rows.length)) continue; // index, mode and rename lines
    if (l.startsWith('+')) { f.rows.push({ kind: 'add', b: b++, text: l.slice(1) }); f.added++; right--; }
    else if (l.startsWith('-')) { f.rows.push({ kind: 'del', a: a++, text: l.slice(1) }); f.removed++; left--; }
    else if (l.startsWith('\\')) f.rows.push({ kind: 'note', text: l.slice(2) });
    else if (inHunk) { f.rows.push({ kind: 'ctx', a: a++, b: b++, text: l.slice(1) }); left--; right--; }
  }
  return files;
}
const strip = (p) => p.replace(/\t.*$/, '').replace(/^[ab]\//, '');

const LIMIT = 1200; // lines of either side compared line by line; more is shown as replaced

/** editRows compares two texts line by line: rows {kind: ctx|add|del, a, b, text}. */
export function editRows(before, after, startA = 1, startB = startA) {
  const x = before === '' ? [] : before.replace(/\n$/, '').split('\n'), y = after === '' ? [] : after.replace(/\n$/, '').split('\n');
  let s = 0, e = 0;
  while (s < x.length && s < y.length && x[s] === y[s]) s++;
  while (e < x.length - s && e < y.length - s && x[x.length - 1 - e] === y[y.length - 1 - e]) e++;
  const mx = x.slice(s, x.length - e), my = y.slice(s, y.length - e), rows = [];
  let a = startA, b = startB;
  const ctx = (t) => rows.push({ kind: 'ctx', a: a++, b: b++, text: t });
  const del = (t) => rows.push({ kind: 'del', a: a++, text: t });
  const add = (t) => rows.push({ kind: 'add', b: b++, text: t });
  x.slice(0, s).forEach(ctx);
  if (mx.length > LIMIT || my.length > LIMIT) { mx.forEach(del); my.forEach(add); }
  else {
    const n = mx.length, m = my.length, w = m + 1, t = new Uint16Array((n + 1) * w);
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) t[i * w + j] = mx[i] === my[j] ? t[(i + 1) * w + j + 1] + 1 : Math.max(t[(i + 1) * w + j], t[i * w + j + 1]);
    let i = 0, j = 0;
    while (i < n || j < m) {
      if (i < n && j < m && mx[i] === my[j]) { ctx(mx[i]); i++; j++; }
      else if (i < n && (j >= m || t[(i + 1) * w + j] >= t[i * w + j + 1])) del(mx[i++]);
      else add(my[j++]);
    }
  }
  x.slice(x.length - e).forEach(ctx);
  return rows;
}

/** patchFiles reads the "*** Begin Patch" format some models write: the same shape as parseDiff. */
export function patchFiles(text) {
  const files = [];
  let f = null;
  for (const l of String(text || '').split('\n')) {
    const m = /^\*\*\* (Add|Update|Delete) File: (.+)$/.exec(l);
    if (m) { f = { path: m[2].trim(), from: '', added: 0, removed: 0, rows: [], op: m[1] }; files.push(f); continue; }
    if (!f || l.startsWith('*** ')) continue;
    if (l.startsWith('@@')) f.rows.push({ kind: 'hunk', text: l.replace(/^@@ ?/, '') });
    else if (l.startsWith('+')) { f.rows.push({ kind: 'add', text: l.slice(1) }); f.added++; }
    else if (l.startsWith('-')) { f.rows.push({ kind: 'del', text: l.slice(1) }); f.removed++; }
    else if (l) f.rows.push({ kind: 'ctx', text: l.slice(1) });
  }
  return files;
}

/** diffStat counts the added and removed rows. */
export const diffStat = (rows) => ({ added: rows.filter((r) => r.kind === 'add').length, removed: rows.filter((r) => r.kind === 'del').length });

/** diffHTML draws rows as a table a screen reader and a copy can follow; signs are real text. */
export function diffHTML(rows, max = 400) {
  const shown = rows.slice(0, max), numbered = rows.some((r) => r.a || r.b);
  const SIGN = { add: '+', del: '-', ctx: ' ' };
  const body = shown.map((r) => (r.kind === 'hunk'
    ? `<div class="dr dr-hunk"><span class="dn"></span>${numbered ? '<span class="dn"></span>' : ''}<span class="dt">${esc(r.text || '⋯')}</span></div>`
    : `<div class="dr dr-${r.kind}">${numbered ? `<span class="dn">${r.a ?? ''}</span><span class="dn">${r.b ?? ''}</span>` : ''}<span class="dt"><span class="ds">${SIGN[r.kind] ?? ''}</span>${esc(r.text) || ' '}</span></div>`)).join('');
  return `<div class="diff ${numbered ? '' : 'diff-plain'}" tabindex="0" role="region" aria-label="Changes"><div class="diff-in">${body}</div></div>${rows.length > max ? `<p class="why">${rows.length - max} more lines.</p>` : ''}`;
}
