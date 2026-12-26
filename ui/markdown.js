// Markdown for replies: a small safe subset written for a chat. It takes text and returns HTML
// text. Every piece of the input is escaped before it is placed, so the only markup in the result
// is what this file writes. Safe to pass to raw(). No network: links are never fetched.
//
// Blocks: fenced code, # headings, tables with alignment, ordered and nested lists, task lists,
// > quotes, --- rules, paragraphs. Inline: code, **bold**, *italic*, ~~struck~~, links.
import { esc } from '/sol.js';

const FENCE = /^(\s*)(`{3,}|~{3,})\s*([\w+#.-]*)[^`]*$/;
const ITEM = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
const HEAD = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
const RULE = /^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/;
const DELIM = /^\s*\|?\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?\s*$/;
const MAX_DEPTH = 8;

/** markdown renders text. previews = {remaining: n} allows that many small inline PNG pictures. */
export function markdown(text, previews = null) {
  return blocks(String(text ?? '').replace(/\r\n?/g, '\n').split('\n'), previews, 0);
}

const indentOf = (l) => /^\s*/.exec(l)[0].replace(/\t/g, '    ').length;
const dedent = (l, n) => {
  let i = 0, w = 0;
  while (i < l.length && w < n && (l[i] === ' ' || l[i] === '\t')) { w += l[i] === '\t' ? 4 : 1; i++; }
  return l.slice(i);
};

function blocks(lines, previews, depth) {
  const inline = (l) => inlineMarkdown(l, previews);
  const out = [];
  let para = [];
  const flush = () => { if (para.length) { out.push('<p>' + para.map(inline).join('<br>') + '</p>'); para = []; } };
  for (let i = 0; i < lines.length;) {
    const line = lines[i];
    if (!line.trim()) { flush(); i++; continue; }
    const fence = FENCE.exec(line);
    if (fence) {
      flush();
      const body = [], close = new RegExp('^\\s*\\' + fence[2][0] + '{' + fence[2].length + ',}\\s*$');
      i++;
      while (i < lines.length && !close.test(lines[i])) body.push(dedent(lines[i++], fence[1].length));
      i++; // the closing fence, or the end of a block that is still streaming
      out.push(codeBlock(fence[3], body.join('\n')));
      continue;
    }
    const head = HEAD.exec(line);
    if (head) {
      flush();
      // The page's own headings are h1 and h2, so a reply's start at h3.
      const n = head[1].length;
      out.push(`<h${Math.min(6, n + 2)} class="md-h${Math.min(4, n)}">${inline(head[2])}</h${Math.min(6, n + 2)}>`);
      i++;
      continue;
    }
    if (RULE.test(line) && !para.length) { out.push('<hr>'); i++; continue; }
    if (/^\s{0,3}>/.test(line) && depth < MAX_DEPTH) {
      flush();
      const body = [];
      while (i < lines.length && /^\s{0,3}>/.test(lines[i])) body.push(lines[i++].replace(/^\s{0,3}>\s?/, ''));
      out.push('<blockquote>' + blocks(body, previews, depth + 1) + '</blockquote>');
      continue;
    }
    if (line.includes('|') && i + 1 < lines.length && DELIM.test(lines[i + 1]) && lines[i + 1].includes('-') && cells(line).length === cells(lines[i + 1]).length) {
      flush();
      const cols = cells(lines[i + 1]).map((c) => (/^:-+:$/.test(c) ? 'c' : /-:$/.test(c) ? 'r' : ''));
      const headRow = cells(line), rows = [];
      i += 2;
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) rows.push(cells(lines[i++]));
      out.push(table(headRow, cols, rows, inline));
      continue;
    }
    if (ITEM.test(line) && depth < MAX_DEPTH) {
      flush();
      const r = list(lines, i, previews, depth);
      out.push(r.html);
      i = r.next;
      continue;
    }
    para.push(line.trimStart());
    i++;
  }
  flush();
  return out.join('');
}

// list reads one list from line i: items at this indent, each with whatever is indented under it.
function list(lines, i, previews, depth) {
  const first = ITEM.exec(lines[i]), base = indentOf(lines[i]);
  const ordered = /\d/.test(first[2]), items = [];
  let loose = false;
  while (i < lines.length) {
    const m = ITEM.exec(lines[i]);
    if (!m || indentOf(lines[i]) < base || indentOf(lines[i]) > base + 1 || /\d/.test(m[2]) !== ordered) break;
    const width = indentOf(lines[i]) + m[2].length + 1, body = [m[3]];
    i++;
    while (i < lines.length) {
      const l = lines[i];
      if (!l.trim()) {
        // A blank line stays inside the item only when indented text follows it.
        const next = lines.slice(i).find((x) => x.trim());
        if (next !== undefined && indentOf(next) > base) { body.push(''); loose = true; i++; continue; }
        break;
      }
      if (indentOf(l) > base + 1 || (ITEM.test(l) ? indentOf(l) > base + 1 : indentOf(l) > base)) { body.push(dedent(l, Math.min(width, indentOf(l)))); i++; continue; }
      break;
    }
    items.push(body);
    let j = i;
    while (j < lines.length && !lines[j].trim()) j++;
    const again = j > i && ITEM.exec(lines[j] || '');
    if (again && indentOf(lines[j]) >= base && indentOf(lines[j]) <= base + 1 && /\d/.test(again[2]) === ordered) i = j;
  }
  const start = ordered ? parseInt(first[2], 10) : 1;
  const li = items.map((body) => {
    const task = /^\[([ xX])\]\s+(.*)$/.exec(body[0]);
    if (task) body[0] = task[2];
    let inner = blocks(body, previews, depth + 1);
    if (!loose) inner = inner.replace(/^<p>([\s\S]*?)<\/p>/, '$1');
    return task ? `<li class="md-task"><input type="checkbox" disabled${task[1] === ' ' ? '' : ' checked'}>${inner}</li>` : `<li>${inner}</li>`;
  }).join('');
  return { html: ordered ? `<ol${start !== 1 ? ` start="${start}"` : ''}>${li}</ol>` : `<ul>${li}</ul>`, next: i };
}

// cells splits a table row at its pipes, not at \| or at a pipe inside `code`.
function cells(line) {
  const out = [];
  let cur = '', code = false;
  const s = line.trim().replace(/^\|/, '');
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\' && s[i + 1] === '|') { cur += '|'; i++; continue; }
    if (s[i] === '`') code = !code && s.indexOf('`', i + 1) > 0;
    if (s[i] === '|' && !code) { out.push(cur.trim()); cur = ''; continue; }
    cur += s[i];
  }
  if (cur.trim() || !s.endsWith('|')) out.push(cur.trim());
  return out;
}

function table(head, cols, rows, inline) {
  const cls = (i) => (cols[i] ? ` class="al-${cols[i]}"` : '');
  const row = (tag, r) => '<tr>' + head.map((_, i) => `<${tag}${cls(i)}>${inline(r[i] ?? '')}</${tag}>`).join('') + '</tr>';
  return `<div class="md-table" tabindex="0" role="region" aria-label="Table"><table><thead>${row('th', head)}</thead><tbody>${rows.map((r) => row('td', r)).join('')}</tbody></table></div>`;
}

/** codeBlock is one block of code with its language and a copy button. */
export function codeBlock(lang, text) {
  return '<div class="codeblock"><div class="code-head"><span>' + esc(lang || 'code') + '</span><button type="button" class="copy" data-copy-code>Copy</button></div><pre class="code"><code>' + esc(text) + '</code></pre></div>';
}

// Format text separately so emphasis cannot change a destination or add markup to attributes.
function emphasis(text) {
  // A backslash keeps the next mark as it is: hold those characters aside while formatting.
  const kept = [];
  return esc(text.replace(/\\([\\`*_{}[\]()#+\-.!|~>])/g, (_, c) => '\uE000' + (kept.push(c) - 1) + '\uE001'))
    .replace(/\*\*((?:[^*\n]|\*(?!\*))+?)\*\*/g, '<strong>$1</strong>')
    .replace(/(^|[^*\w])\*([^*\s][^*\n]*?)\*(?![*\w])/g, '$1<em>$2</em>')
    .replace(/(^|[^\w_])__([^_\n]+)__(?!\w)/g, '$1<strong>$2</strong>')
    .replace(/(^|[^\w_])_([^_\s][^_\n]*?)_(?!\w)/g, '$1<em>$2</em>')
    .replace(/~~([^~\n]+)~~/g, '<del>$1</del>')
    .replace(/\uE000(\d+)\uE001/g, (_, n) => esc(kept[n] ?? ''));
}

// Only decode PNG bytes already delivered in the reply. Never turn model URLs into
// requests. Check the signature and IHDR dimensions before handing bytes to the browser.
function smallPNG(src) {
  const prefix = 'data:image/png;base64,';
  if (!src.startsWith(prefix) || src.length > 512 * 1024) return false;
  const body = src.slice(prefix.length);
  if (body.length < 44 || body.length % 4 || !/^[A-Za-z0-9+/]+={0,2}$/.test(body)) return false;
  const header = atob(body.slice(0, 32));
  if (!header.startsWith('\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR')) return false;
  const bytes = new DataView(Uint8Array.from(header, c => c.charCodeAt(0)).buffer);
  const w = bytes.getUint32(16), h = bytes.getUint32(20);
  return w > 0 && h > 0 && w <= 2048 && h <= 2048 && w * h <= 2097152;
}

// Parse once using browser URL semantics (including normalization of numeric IPs).
// Offer public DNS names only. A link is never fetched by the renderer.
export function publicLink(raw) {
  if (!/^https?:\/\/[^/\\]/i.test(raw) || /[\\\x00-\x20]/.test(raw)) return null;
  let u;
  try { u = new URL(raw); } catch { return null; }
  const host = u.hostname.replace(/\.$/, '');
  if (u.username || u.password || !/^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$/.test(host) ||
      /(?:^|\.)(?:localhost|local|internal|lan|home|arpa|onion)$/.test(host)) return null;
  for (const key of u.searchParams.keys()) {
    if (/^(?:(?:access|refresh)[_-]?)?token$|^(?:api[_-]?key|password|authorization|signature|secret|sessionid)$/i.test(key)) return null;
  }
  return u;
}

function inlineMarkdown(s, previews) {
  return s.split(/(`[^`\n]+`)/).map((part, k) => {
    if (k % 2 === 1) return '<code>' + esc(part.slice(1, -1)) + '</code>';
    // Support a balanced pair in a source URL, e.g. a Wikipedia article.
    const links = /(!?)\[([^\[\]\n]*)\]\(((?:[^()\s]|\([^()\s]*\))+)\)|(?<![\w/])https?:\/\/[^\s<>"'`]+/gi;
    let out = '', from = 0;
    for (const m of part.matchAll(links)) {
      out += emphasis(part.slice(from, m.index));
      let dest = m[3] || m[0];
      if (!m[3]) {
        dest = dest.replace(/[.,;:!?\]}]+$/, '');
        if (dest.endsWith(')') && !dest.includes('(')) dest = dest.slice(0, -1);
      }
      from = m.index + (m[3] ? m[0].length : dest.length);
      const image = m[1] === '!';
      if (image && previews?.remaining > 0 && smallPNG(dest)) {
        previews.remaining--;
        out += `<img class="reply-image" loading="lazy" src="${dest}" alt="${esc(m[2] || 'Image')}">`;
        continue;
      }
      const label = image ? 'Image unavailable inline · ' + (m[2] || 'Open image') : m[2] || dest;
      const url = publicLink(dest);
      if (!url) {
        out += image ? esc('Image unavailable · ' + (m[2] || 'No preview')) : esc(m[3] ? m[0] : dest);
        continue;
      }
      out += `<a href="${esc(url.href)}" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer">${m[2] ? emphasis(label) : esc(label)}</a>`;
    }
    return out + emphasis(part.slice(from));
  }).join('');
}
