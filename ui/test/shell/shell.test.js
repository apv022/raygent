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

// settled waits for a dialog's opening animation to finish.
const settled = (a, sel) => until(() => { const d = a.$(sel); const r = d?.getBoundingClientRect(); return r && r.height && r.bottom <= a.w.innerHeight + 0.5 && !d.getAnimations().length; }, sel + ' to settle');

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

// ---------- the chat-first shell ----------

const sessions = async () => (await (await import('/sol.js')).call('raygent.sessions', {})).sessions.length;

test('360×740: Chat is the default; history is a drawer that Back closes first', async () => {
  const a = await app(360, 740);
  assert.ok(!a.$('#modes') && !a.$('.mode-tab'), 'no Chat/Coder switch');
  assert.equal(a.$('#app').dataset.mode, 'chat');
  reachable(a, '#side-open');
  reachable(a, '#side-new');
  reachable(a, '#send');
  noSideScroll(a);
  click(a, '#side-open');
  await sleep(300);
  reachable(a, '#new');
  reachable(a, '#search');
  assert.ok(a.$('.sess-open'), 'history lists sessions');
  assert.ok(a.w.raygentBack(), 'Back is handled');
  assert.ok(a.$('#app').dataset.drawer !== 'open', 'Back closed the drawer');
  // Ctrl+K opens the drawer at the search field.
  a.d.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  assert.equal(a.$('#app').dataset.drawer, 'open');
  assert.equal(a.d.activeElement, a.$('#search'));
  a.d.activeElement.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert.ok(a.$('#app').dataset.drawer !== 'open', 'Escape closed the drawer');
  noSideScroll(a);
});

test('1440×900: history is a sidebar; the composer + menu has the secondary actions', async () => {
  const a = await app(1440, 900);
  const side = a.$('#side').getBoundingClientRect();
  assert.ok(side.width > 200 && side.left >= 0, 'the sidebar is shown');
  click(a, '#plus');
  const labels = [...a.d.querySelectorAll('#menu button')].map((b) => b.textContent.trim());
  assert.ok(labels.some((l) => l.startsWith('Attach a file')) && labels.some((l) => l.startsWith('Use an artifact')) && labels.some((l) => l.startsWith('New coding task')), labels.join(' | '));
  assert.equal(a.d.activeElement, a.d.querySelector('#menu button'), 'the first item has focus');
  a.d.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert.ok(a.$('#menu').hidden, 'Escape closed the menu');
  assert.equal(a.d.activeElement, a.$('#plus'), 'focus is back on +');
});

for (const [w, h] of [[360, 740], [1440, 900]]) {
  test(`${w}×${h}: New coding task opens a separate, empty Coder task and runs nothing`, async () => {
    const a = await app(w, h);
    const before = await sessions();
    click(a, '#plus');
    a.d.querySelector('#menu [data-act="new-coder"]').click();
    await until(() => a.$('#coder-dialog dialog[open]') && a.$('#cf-device option'), 'the dialog');
    assert.ok(a.$('#cf-folder').value, 'the folder is filled in');
    await settled(a, '#coder-dialog dialog');
    assert.ok(/Nothing runs until you send/.test(a.$('#cf-note').textContent), a.$('#cf-note').textContent);
    reachable(a, '#cf-open');
    a.$('#cf-open').click();
    await until(() => a.$('#app').dataset.mode === 'coder' && !a.$('#coder-dialog dialog[open]'), 'the Coder task');
    assert.ok(!a.$('#coder-bar').hidden, 'the Coder strip shows');
    assert.ok(/Nothing runs until you send/.test(a.$('#coder-bar').textContent));
    assert.equal(await sessions(), before, 'nothing started');
    noSideScroll(a);
    reachable(a, '#send');
  });
}

test('360×740: Continue in Coder carries the last exchange as an editable draft', async () => {
  const a = await app(360, 740);
  type(a, 'Explain what pairing does');
  a.$('#compose').requestSubmit();
  await until(() => a.$('.msg-actions'), 'the reply');
  const chat = decodeURIComponent(a.w.location.hash.slice(1));
  const before = await sessions();
  click(a, '[data-menu-cur]');
  a.d.querySelector('#menu [data-act="continue-coder"]').click();
  await until(() => !a.$('#cf-preview').hidden, 'the preview');
  assert.ok(a.$('#cf-preview').textContent.includes('I asked: Explain what pairing does'));
  a.$('#cf-open').click();
  await until(() => a.$('#app').dataset.mode === 'coder' && a.$('#text').value, 'the Coder draft');
  assert.ok(a.$('#text').value.includes('Continuing from the chat'), a.$('#text').value);
  assert.equal(await sessions(), before, 'nothing started');
  await until(() => [...a.d.querySelectorAll('.sess-open')].some((b) => b.dataset.id === chat), `the chat ${chat} in the history`);
});

test('360×740: an unreachable paired desktop fails in the dialog; nothing runs, nothing changes', async () => {
  const a = await app(360, 740);
  const before = await sessions();
  a.w.raygentBack();
  click(a, '#side-open');
  await sleep(250);
  click(a, '#new-coder');
  await until(() => a.$('#cf-device option[value="dev-desktop"]'), 'the device list');
  a.$('#cf-device').value = 'dev-desktop';
  a.$('#cf-device').dispatchEvent(new a.w.Event('change'));
  assert.ok(a.$('#cf-folder-row').hidden, 'the remote folder is set there');
  a.$('#cf-open').click();
  await until(() => !a.$('#cf-error').hidden, 'the error');
  await settled(a, '#coder-dialog dialog');
  assert.ok(/not reachable/.test(a.$('#cf-error').textContent) && /unchanged/.test(a.$('#cf-error').textContent), a.$('#cf-error').textContent);
  assert.ok(a.$('#coder-dialog dialog[open]'), 'the dialog stays');
  reachable(a, '#cf-cancel');
  assert.equal(await sessions(), before, 'nothing started');
  const st = await (await import('/sol.js')).call('raygent.settings', {});
  assert.equal(st.host, '', 'Run tasks on is unchanged');
  assert.ok(a.w.raygentBack(), 'Back closes the dialog');
  assert.ok(!a.$('#coder-dialog dialog[open]'));
});
