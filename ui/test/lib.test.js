// Tests for ui/lib.js: the timeline reducer, the markdown renderer and helpers. Run with
// `make browser-test` (headless Firefox, no Node).
import { test, assert } from '/kit/testing.js';
import { Timeline, markdown, modeOf, artifactFileName } from '../lib.js';

const ev = (seq, type, extra = {}) => ({ seq, type, time: '2026-12-13T00:00:00Z', ...extra });

test('timeline ignores replayed events', () => {
  const tl = new Timeline();
  assert.ok(tl.apply(ev(1, 'user', { text: 'hi' })));
  assert.ok(tl.apply(ev(2, 'text', { text: 'he' })));
  assert.ok(tl.apply(ev(3, 'text', { text: 'llo' })));
  assert.ok(!tl.apply(ev(2, 'text', { text: 'llo' })), 'a replay is ignored');
  assert.equal(tl.items.length, 2);
  assert.equal(tl.items[1].text, 'hello');
});

test('a typed artifact event makes one card; a code fence makes none', () => {
  const tl = new Timeline();
  tl.apply(ev(1, 'user', { text: 'build a wave simulator' }));
  tl.apply(ev(2, 'text', { text: '```html\n<script>alert(1)</script>\n```' }));
  assert.equal(tl.items.filter((i) => i.kind === 'artifact').length, 0, 'fences are text');
  tl.apply(ev(3, 'artifact', { artifact: { id: 'a-0123456789abcdef', rev: 1, title: 'Wave', kind: 'html' } }));
  tl.apply(ev(4, 'artifact', {}));
  const cards = tl.items.filter((i) => i.kind === 'artifact');
  assert.equal(cards.length, 1);
  assert.equal(cards[0].ref.id, 'a-0123456789abcdef');
});

test('markdown escapes before formatting', () => {
  const out = markdown('**hi** <img src=x onerror=alert(1)>');
  assert.ok(out.includes('<strong>hi</strong>'));
  assert.ok(!out.includes('<img'), out);
});

test('sessions from before modes are Coder', () => {
  assert.equal(modeOf({}), 'coder');
  assert.equal(modeOf({ mode: 'coder' }), 'coder');
  assert.equal(modeOf({ mode: 'chat' }), 'chat');
  assert.equal(modeOf({ mode: 'other' }), 'coder');
});

test('artifact download names are safe', () => {
  assert.equal(artifactFileName('Wave simulator!', 'html'), 'Wave-simulator.html');
  assert.equal(artifactFileName('../../etc/passwd', 'markdown'), 'etcpasswd.md');
  assert.equal(artifactFileName('', 'markdown'), 'artifact.md');
});
