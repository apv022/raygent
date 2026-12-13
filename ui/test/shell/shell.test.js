// The real app (scripted dev core, synthetic data) in iframes of phone and desktop sizes:
// layout regressions that unit tests can't see. Desktop browser simulation: an iframe's size
// stands in for a phone's viewport with the soft keyboard up (resizes-content).
import { test, assert } from '/kit/testing.js';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(fn, what, ms = 8000) {
  const end = Date.now() + ms;
  for (;;) {
    let v;
    try { v = fn(); } catch { v = null; }
    if (v) return v;
    if (Date.now() > end) throw new Error('timed out waiting for ' + what);
    await sleep(25);
  }
}

// app opens the UI at w×h and resolves once it has rendered.
export async function app(w, h, hash = '') {
  sessionStorage.clear();
  const f = document.createElement('iframe');
  f.width = String(w);
  f.height = String(h);
  f.src = '/' + hash;
  document.getElementById('stage').replaceChildren(f);
  await new Promise((r) => f.addEventListener('load', r, { once: true }));
  const d = f.contentDocument;
  await until(() => d.getElementById('model-chip')?.textContent.trim(), 'the app to start');
  return { f, d, w: f.contentWindow, $: (s) => d.querySelector(s) };
}

const type = (a, text) => {
  const t = a.$('#text');
  t.focus();
  t.value = text;
  t.dispatchEvent(new a.w.Event('input', { bubbles: true }));
};
const click = (a, sel) => { const e = a.$(sel); if (!e) throw new Error('no ' + sel); e.click(); };

// reachable: inside the viewport and the topmost thing at its centre (a real tap lands on it).
function reachable(a, sel) {
  const e = a.$(sel);
  assert.ok(e, `${sel} exists`);
  const r = e.getBoundingClientRect();
  const W = a.w.innerWidth, H = a.w.innerHeight;
  assert.ok(r.width > 0 && r.height > 0, `${sel} is shown`);
  assert.ok(r.left >= 0 && r.right <= W + 0.5 && r.top >= 0 && r.bottom <= H + 0.5,
    `${sel} at ${Math.round(r.left)}–${Math.round(r.right)} × ${Math.round(r.top)}–${Math.round(r.bottom)} is inside ${W}×${H}`);
  const hit = a.d.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
  assert.ok(hit && (hit === e || e.contains(hit)), `${sel} is not covered (hit ${hit?.id || hit?.className || hit?.tagName})`);
}
const noSideScroll = (a) => {
  const W = a.w.innerWidth;
  assert.ok(a.d.documentElement.scrollWidth <= W, `page is ${a.d.documentElement.scrollWidth}px wide in ${W}px`);
  for (const e of a.d.querySelectorAll('#app, #main, #chat, .compose, .field, .canvas')) {
    const r = e.getBoundingClientRect();
    if (r.width) assert.ok(r.right <= W + 0.5, `${e.id || e.className} ends at ${Math.round(r.right)} in ${W}`);
  }
};

async function waveChat(a) {
  type(a, 'Build a wave simulator for the layout test');
  a.$('#compose').requestSubmit();
  await until(() => a.$('[data-art-open]'), 'the artifact card');
}

for (const [w, h] of [[360, 400], [320, 360]]) {
  test(`${w}×${h}: an open artifact and a two-line draft keep Send and Close reachable`, async () => {
    const a = await app(w, h);
    await waveChat(a);
    click(a, '[data-art-open]');
    await until(() => !a.$('#canvas').hidden && a.$('.art-frame'), 'the canvas');
    type(a, 'Build a wave simulator 360\nPlease include a reset button.');
    await sleep(50);
    noSideScroll(a);
    reachable(a, '#send');
    reachable(a, '#canvas-close');
    reachable(a, '#text');
    a.$('#canvas-close').focus(); // and with the keyboard down
    await sleep(30);
    reachable(a, '#send');
    reachable(a, '#canvas-close');
    // Sharing the room with the conversation keeps them reachable too.
    click(a, '#canvas-size');
    await sleep(30);
    reachable(a, '#send');
    reachable(a, '#canvas-close');
    noSideScroll(a);
  });

  test(`${w}×${h}: Escape and Back close the canvas first and keep the draft and files`, async () => {
    const a = await app(w, h);
    await waveChat(a);
    click(a, '[data-art-open]');
    await until(() => a.$('.art-frame'), 'the canvas');
    click(a, '#canvas-use'); // attaches the artifact and closes the dock
    await until(() => a.$('#files .file-pill'), 'the attached file');
    type(a, 'first line\nsecond line');
    click(a, '[data-art-open]');
    await until(() => !a.$('#canvas').hidden, 'the canvas again');
    assert.ok(a.w.raygentBack(), 'Back is handled');
    assert.ok(a.$('#canvas').hidden, 'Back closed the canvas');
    assert.equal(a.$('#text').value, 'first line\nsecond line', 'the draft stays');
    assert.ok(a.$('#files .file-pill'), 'the attached file stays');
    click(a, '[data-art-open]');
    await until(() => !a.$('#canvas').hidden, 'the canvas a third time');
    a.d.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    assert.ok(a.$('#canvas').hidden, 'Escape closed the canvas');
    reachable(a, '#send');
    noSideScroll(a);
  });

  test(`${w}×${h}: a long title and a file don't widen the page`, async () => {
    const a = await app(w, h);
    await waveChat(a);
    const id = decodeURIComponent(a.w.location.hash.slice(1));
    const { call } = await import('/sol.js');
    await call('raygent.rename', { session: id, title: 'A very long title that keeps going well past the width of any phone screen at all' });
    const b = await app(w, h, '#' + encodeURIComponent(id));
    await until(() => b.$('.who-title')?.textContent.includes('very long'), 'the long title');
    type(b, 'x'.repeat(30) + '\n' + 'y'.repeat(30));
    noSideScroll(b);
    reachable(b, '#send');
  });
}

test('1440×900: the canvas is a pane beside the chat', async () => {
  const a = await app(1440, 900);
  await waveChat(a);
  click(a, '[data-art-open]');
  await until(() => a.$('.art-frame'), 'the canvas');
  const c = a.$('#canvas').getBoundingClientRect(), s = a.$('#scroll').getBoundingClientRect();
  assert.ok(c.left >= s.right - 1, `canvas (${c.left}) is right of the chat (${s.right})`);
  assert.ok(c.height > 800, 'the canvas is full height');
  reachable(a, '#send');
  reachable(a, '#canvas-close');
});
