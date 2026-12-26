// Terminal output as HTML text: SGR colours and weights become classes, carriage returns and
// backspaces act as they do on a terminal's current line, and every other control sequence is
// dropped. Input is escaped, so the result is safe for raw().
import { esc } from '/sol.js';

const NAMES = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];
// CSI, OSC (ended by BEL or ST), and two-character escapes.
const SEQ = /\x1b(?:\[([0-9;:?<=>]*)[ -/]*([@-~])|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[PX^_][^\x1b]*(?:\x1b\\)?|[ -/]*[0-~])/y;

function sgr(st, params) {
  const p = params.split(/[;:]/).map((x) => (x === '' ? 0 : parseInt(x, 10)));
  for (let i = 0; i < p.length; i++) {
    const n = p[i];
    if (n === 0) Object.assign(st, { fg: '', b: false, d: false, i: false, u: false, inv: false });
    else if (n === 1) st.b = true;
    else if (n === 2) st.d = true;
    else if (n === 3) st.i = true;
    else if (n === 4) st.u = true;
    else if (n === 7) st.inv = true;
    else if (n === 22) st.b = st.d = false;
    else if (n === 23) st.i = false;
    else if (n === 24) st.u = false;
    else if (n === 27) st.inv = false;
    else if (n >= 30 && n <= 37) st.fg = NAMES[n - 30];
    else if (n >= 90 && n <= 97) st.fg = NAMES[n - 90];
    else if (n === 39) st.fg = '';
    else if (n === 38 || n === 48) {
      const idx = p[i + 1] === 5 ? p[i + 2] : -1;
      if (n === 38) st.fg = idx >= 0 && idx < 16 ? NAMES[idx % 8] : '';
      i += p[i + 1] === 5 ? 2 : p[i + 1] === 2 ? 4 : 0;
    }
  }
}

const classOf = (st) => [st.fg && 'a-' + st.fg, st.b && 'a-b', st.d && 'a-d', st.i && 'a-i', st.u && 'a-u', st.inv && 'a-inv'].filter(Boolean).join(' ');

/** ansi returns {html, text}: the screen text with its colours, and plain for copying. */
export function ansi(input) {
  const s = String(input ?? '');
  const st = { fg: '', b: false, d: false, i: false, u: false, inv: false };
  let cls = '', line = [], col = 0;
  const html = [], text = [];
  const flush = (nl) => {
    let run = '', cur = '', plain = '';
    for (const c of line) {
      const [ch, k] = c || [' ', ''];
      if (k !== cur) { if (run) html.push(cur ? `<span class="${cur}">${esc(run)}</span>` : esc(run)); run = ''; cur = k; }
      run += ch;
      plain += ch;
    }
    if (run) html.push(cur ? `<span class="${cur}">${esc(run)}</span>` : esc(run));
    text.push(plain + (nl ? '\n' : ''));
    if (nl) html.push('\n');
    line = [];
    col = 0;
  };
  for (let i = 0; i < s.length;) {
    const ch = s[i];
    if (ch === '\x1b') {
      SEQ.lastIndex = i;
      const m = SEQ.exec(s);
      if (!m) { i++; continue; }
      i += m[0].length;
      const n = parseInt(m[1], 10) || 0;
      if (m[2] === 'm') { sgr(st, m[1]); cls = classOf(st); }
      else if (m[2] === 'K') { if (n === 2) line = []; else if (n === 0) line.length = Math.min(line.length, col); }
      else if (m[2] === 'G') col = Math.max(0, (n || 1) - 1);
      else if (m[2] === 'C') col += n || 1;
      else if (m[2] === 'D') col = Math.max(0, col - (n || 1));
      continue;
    }
    i++;
    if (ch === '\n') flush(true);
    else if (ch === '\r') col = 0;
    else if (ch === '\b') col = Math.max(0, col - 1);
    else if (ch === '\t') { const to = (col >> 3) * 8 + 8; while (col < to) line[col++] = [' ', cls]; }
    else if (ch >= ' ' && ch !== '\x7f') line[col++] = [ch, cls];
  }
  if (line.length) flush(false);
  return { html: html.join(''), text: text.join('') };
}

/** tailOf keeps the last max characters of a stream, from the start of a line. */
export function tailOf(s, max) {
  if (s.length <= max) return s;
  const cut = s.slice(-max), nl = cut.indexOf('\n');
  return nl >= 0 && nl < max - 1 ? cut.slice(nl + 1) : cut;
}
