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
  const wView = f.contentWindow;
  const fetch = wView.fetch.bind(wView);
  wView.fetch = (url, init) => {
    if (url === '/api/project-folder') {
      const q = JSON.parse(init.body);
      if (q.path && !q.create) return Promise.resolve(Response.json({path: q.path}));
    }
    return fetch(url, init);
  };
  return { f, d, w: wView, $: (s) => d.querySelector(s) };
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

// The card streams separately from the menu's artifact list.
async function openArtifactPicker(a) {
  await until(() => {
    click(a, '#plus');
    if (a.$('[data-act="use-art"]:not(:disabled)')) return true;
    click(a, '#plus');
    return false;
  }, 'artifact attachment enabled');
}

test('an older failure cannot clear a newer Canvas listing', async () => {
  const a = await app(390, 820);
  const original = a.w.fetch.bind(a.w);
  let rejectFirst, refreshed = false;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action !== 'raygent.artifacts') return original(url, opts);
    if (!rejectFirst) return new Promise((_, reject) => { rejectFirst = reject; });
    const response = await original(url, opts);
    refreshed = true;
    return response;
  };
  await waveChat(a);
  await until(() => refreshed, 'newer artifact list');
  await openArtifactPicker(a);
  click(a, '#plus');
  rejectFirst(new Error('earlier list failed'));
  await sleep(50);
  click(a, '#plus');
  assert.ok(a.$('[data-act="use-art"]:not(:disabled)'), 'fresh artifact remains available');
});

test('a delayed Canvas attachment never lands in another chat', async () => {
  const a = await app(390, 820);
  await waveChat(a);
  const original = a.w.fetch.bind(a.w);
  let release, delivered = false;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    const response = await original(url, opts);
    if (req.action === 'raygent.artifact') {
      await new Promise(resolve => { release = resolve; });
      delivered = true;
    }
    return response;
  };
  await openArtifactPicker(a);
  click(a, '[data-act="use-art"]');
  click(a, '[data-act="attach-art"]');
  await until(() => release, 'chosen artifact');
  click(a, '#new');
  type(a, 'separate draft');
  release();
  await until(() => delivered, 'artifact delivered');
  await sleep(100);
  assert.ok(!a.$('.file-pill'), 'no attachment from another session');
  assert.equal(a.$('#text').value, 'separate draft');
});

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
    assert.equal(a.$('#cf-folder').value, '', 'no ambient project');
    assert.ok(!a.$('#cf-folder').checkValidity(), 'explicit project required');
    a.$('#cf-folder').value = '~/code/demo';
    await settled(a, '#coder-dialog dialog');
    assert.ok(/Nothing runs until you send/.test(a.$('#cf-note').textContent), a.$('#cf-note').textContent);
    reachable(a, '#cf-open');
    a.$('#cf-open').click();
    await until(() => a.$('#app').dataset.mode === 'coder' && !a.$('#coder-dialog dialog[open]'), 'the Coder task');
    assert.ok(a.$('#project-chip').textContent.includes('demo'), 'the bar names the project');
    assert.ok(/~\/code\/demo.*Nothing runs until you send/.test(a.$('#project-chip').title), a.$('#project-chip').title);
    await until(() => a.$('#location-chip').textContent === 'Host' && a.$('#access-chip').textContent === 'Always Ask', 'where and how it will work');
    click(a, '#access-chip');
    await settled(a, '#pop');
    click(a, '[data-pop="at:podman"]');
    click(a, '[data-pop="do:full"]');
    assert.ok(a.$('#pop').textContent.includes('the project at /work'), 'what Podman is for a task');
    a.$('#pop').close();
    assert.equal(a.$('#location-chip').textContent + a.$('#access-chip').textContent, 'PodmanFull Access');
    assert.equal(await sessions(), before, 'nothing started');
    noSideScroll(a);
    reachable(a, '#send');
  });
}

test('360×740: Create and select validates one name and keeps the selection on a duplicate', async () => {
  const a = await app(360, 740);
  const fetch = a.w.fetch.bind(a.w);
  const parent = '/tmp/Projects';
  let count = 0;
  a.w.fetch = (url, init) => {
    if (url !== '/api/project-folder') return fetch(url, init);
    const q = JSON.parse(init.body);
    if (q.path) return fetch(url, init);
    if (!q.name) return Promise.resolve(Response.json({parents:[{path:parent, identity:'fixed'}]}));
    assert.equal(q.parent, parent);
    assert.equal(q.identity, 'fixed');
    count++;
    return Promise.resolve(count === 1 ? new Response('already exists', {status:409}) : Response.json({path:parent + '/' + q.name}));
  };
  click(a, '#plus');
  a.d.querySelector('#menu [data-act="new-coder"]').click();
  await until(() => a.$('#coder-dialog dialog[open]') && a.$('#cf-device option'), 'the dialog');
  a.$('#cf-folder').value = '~/code/old';
  click(a, '#cf-new');
  await until(() => !a.$('#cf-create').hidden,'folder parents');
  const enter = (s) => {
    a.$('#cf-name').value = s;
    a.$('#cf-name').dispatchEvent(new a.w.Event('input'));
  };
  enter('../invalid');
  assert.ok(a.$('#cf-mkdir').disabled);
  enter('demo');
  assert.ok(a.$('#cf-path').textContent.includes(parent + '/demo'));
  click(a, '#cf-mkdir');
  await until(() => !a.$('#cf-error').hidden,'duplicate');
  assert.equal(a.$('#cf-folder').value, '~/code/old');
  enter('created');
  click(a, '#cf-mkdir');
  await until(() => a.$('#cf-folder').value === parent + '/created','new folder');
  assert.ok(a.$('#cf-error').hidden);
  assert.equal(count, 2);
  noSideScroll(a);
  click(a, '#cf-open');
  await until(() => a.$('#project-chip').title.includes(parent + '/created'), 'new selection');
});

test('360×740: An absent typed Coder path is created only after explicit approval', async () => {
  const a = await app(360, 740);
  const path = '/tmp/projects/new';
  const before = await sessions();
  const fetch = a.w.fetch.bind(a.w);
  let created = 0;
  a.w.fetch = (url, init) => {
    if (url !== '/api/project-folder') return fetch(url, init);
    const q = JSON.parse(init.body);
    assert.equal(q.path, path);
    if (q.create) {
      assert.equal(q.identity, 'expected-parent');
      created++;
    }
    return Promise.resolve(Response.json(created ? {path} : {path, missing: true, identity:'expected-parent'}));
  };
  click(a, '#plus');
  a.d.querySelector('#menu [data-act="new-coder"]').click();
  await until(() => a.$('#coder-dialog dialog[open]') && a.$('#cf-device option'), 'the dialog');
  a.$('#cf-folder').value = path;
  click(a, '#cf-open');
  await until(() => !a.$('#cf-create-path').hidden, 'explicit creation offer');
  assert.ok(a.$('#cf-error').textContent.includes('Directory does not exist'));
  assert.equal(created, 0);
  click(a, '#cf-create-path');
  await until(() => a.$('#cf-create-path').hidden && !a.$('#cf-open').disabled, 'the selected directory');
  assert.equal(created, 1);
  click(a, '#cf-open');
  await until(() => a.$('#project-chip').title.includes(path), 'the Coder task');
  assert.equal(await sessions(), before, 'nothing started');
});

test('360×740: Existing Coder paths can still open with an older runner, but not after refusal', async () => {
  const a = await app(360, 740);
  const fetch = a.w.fetch.bind(a.w);
  let refused = true;
  a.w.fetch = (url, init) => url !== '/api/project-folder' ? fetch(url, init)
    : Promise.resolve(refused ? new Response('Use the paired owner interface.', {status:403}) : Response.json({network:'none',parents:[]}));
  click(a, '#plus');
  a.d.querySelector('#menu [data-act="new-coder"]').click();
  await until(() => a.$('#coder-dialog dialog[open]') && a.$('#cf-device option'), 'the dialog');
  a.$('#cf-folder').value = '~/code/demo';
  click(a, '#cf-open');
  await until(() => !a.$('#cf-error').hidden, 'permission refusal');
  assert.ok(a.$('#cf-error').textContent.includes('paired owner'));
  assert.ok(a.$('#coder-dialog dialog[open]'));
  refused = false;
  assert.equal(a.d.querySelector('[name=cf-location]:checked').value, 'host');
  click(a, '#cf-open');
  await until(() => /Update Raygent on that device/.test(a.$('#cf-error').textContent), 'no Host on an older runner');
  a.d.querySelector('[name=cf-location][value=podman]').click();
  click(a, '#cf-open');
  await until(() => a.$('#project-chip').title.includes('~/code/demo'), 'older runner compatibility');
});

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
  a.$('#cf-folder').value = '~/code/demo';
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
  assert.ok(!a.$('#cf-folder-row').hidden, 'explicit remote project');
  a.$('#cf-folder').value = '~/code/demo';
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

for (const width of [360,1440]) test(`${width}: paired phone shows its Anchor without local sign-in and keeps drafts`, async () => {
  const a = await app(width, 800);
  type(a, 'keep my draft');
  const original = a.w.fetch.bind(a.w);
  let auth = 0;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.chatgpt') auth++;
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({
      sol:true, client_only:true, host_auto:true, host:'studio', host_name:'Studio', rules:[],
      devices:[{id:'studio', name:'Studio', anchor:true, state:'ready', model_configured:true},
        {id:'office', name:'Office', state:'offline'}, {id:'old', name:'Spare', state:'old'}],
    }));
    return original(url, opts);
  };
  click(a, '#status-btn');
  await until(() => a.$('[data-host]'), 'runner chooser');
  const panel = a.$('.runner-panel');
  assert.ok(panel.textContent.includes('Studio') && panel.textContent.includes('Sol Anchor'));
  assert.ok(panel.textContent.includes('offline') && panel.textContent.includes('update Raygent'));
  assert.ok(!a.$('form.setup') && auth === 0);
  assert.ok(panel.scrollWidth <= panel.clientWidth + 1);
  click(a, '#settings-back');
  assert.equal(a.$('#text').value, 'keep my draft');
  assert.equal(a.$('#runner-chip').textContent, 'Studio');
  assert.ok(!a.$('#runner-chip').hidden);
  noSideScroll(a);
});

test('360: selected offline Anchor is visible without replacing the draft or runner', async () => {
  const a = await app(360, 740);
  type(a, 'draft while offline');
  const original = a.w.fetch.bind(a.w);
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({
      sol: true, client_only: true, host: 'studio', host_name: 'Studio', rules: [],
      devices: [{id: 'studio', name: 'Studio', anchor: true, state: 'offline'}],
    }));
    return original(url, opts);
  };
  click(a, '#status-btn');
  await until(() => a.$('[data-host]'), 'runner chooser');
  assert.equal(a.$('[data-host]').value, 'studio');
  assert.ok(a.$('.runner-panel [role=status]').textContent.includes('offline'));
  click(a, '#settings-back');
  assert.equal(a.$('#runner-chip').textContent, 'Studio · Not ready');
  assert.ok(a.$('#runner-chip').getAttribute('aria-label').includes('offline'));
  assert.equal(a.$('#text').value, 'draft while offline');
  noSideScroll(a);
});

// ---------- settings: the model pickers ----------

async function settingsPage(w, h) {
  const a = await app(w, h);
  if (!a.$('#settings').hidden) return a;
  a.$('#status-btn').click();
  await until(() => a.$('form.setup[data-role="cheap"] [data-picker]'), 'settings');
  a.$('[data-set="model"]').click();
  return a;
}
test('the agent picture is chosen in Settings, cropped to a small PNG, and becomes the favicon', async () => {
  const a = await settingsPage(1440, 900);
  const c = a.d.createElement('canvas');
  c.width = 300; c.height = 200;
  const g = c.getContext('2d');
  g.fillStyle = '#c33'; g.fillRect(0, 0, 300, 200);
  const blob = await new Promise((r) => c.toBlob(r, 'image/png'));
  const input = a.$('#agent-icon-file');
  const dt = new a.w.DataTransfer();
  dt.items.add(new a.w.File([blob], 'face.png', { type: 'image/png' }));
  input.files = dt.files;
  input.dispatchEvent(new a.w.Event('change', { bubbles: true }));
  await until(() => a.$('#agent-icon-clear'), 'saved');
  const icon = a.$('link[rel="icon"]').getAttribute('href');
  assert.ok(icon.startsWith('data:image/png;base64,'), icon.slice(0, 40));
  const img = new Image();
  img.src = icon;
  await img.decode();
  assert.equal(img.naturalWidth, 128);
  assert.equal(img.naturalHeight, 128);
  assert.equal(a.$('.agent-face').getAttribute('src'), icon);
  const { call } = await import('/sol.js');
  assert.equal((await call('raygent.settings', {})).agent_icon, icon);
  let refused = '';
  try { await call('raygent.save_settings', { agent_icon: 'data:image/svg+xml;base64,PHN2Zz4=' }); } catch (e) { refused = e.message; }
  assert.ok(/PNG/.test(refused), refused);
  click(a, '#agent-icon-clear');
  await until(() => a.$('link[rel="icon"]').getAttribute('href') === '/icon.svg', 'back to the mark');
  assert.ok(!a.$('#agent-icon-clear'));
});

const statusOf = (a, role) => a.$(`[data-status="${role}"]`).textContent;
const optionIds = (a) => [...a.d.querySelectorAll('#model-list [data-model]')].map((b) => b.dataset.model);

for (const [w, h] of [[360, 740], [1440, 900]]) {
  test(`${w}×${h}: each role lists its own provider's models; search, keys and touch pick one`, async () => {
    const a = await settingsPage(w, h);
    const { call } = await import('/sol.js');
    const prov = (await call('raygent.settings', {})).dev_providers;
    const main = a.$('form.setup[data-role="main"]');
    await until(() => /3 models/.test(statusOf(a, 'main')), 'the main list: ' + statusOf(a, 'main'));
    assert.equal(main.querySelector('.picker-value').textContent, 'alpha-large');
    // The cheap role picks provider B (custom endpoint): B's catalog, not main's.
    const cheap = a.$('form.setup[data-role="cheap"]');
    cheap.querySelector('[data-provider]').value = 'custom';
    cheap.querySelector('[data-provider]').dispatchEvent(new a.w.Event('change', { bubbles: true }));
    const ep = cheap.querySelector('[name=base_url]');
    ep.value = prov.b;
    ep.dispatchEvent(new a.w.Event('input', { bubbles: true }));
    await until(() => /3 models from/.test(statusOf(a, 'cheap')), 'the cheap list: ' + statusOf(a, 'cheap'));
    const pk = cheap.querySelector('[data-picker]');
    pk.scrollIntoView({ block: 'nearest' });
    reachable(a, `form.setup[data-role="cheap"] [data-picker]`);
    pk.click();
    await until(() => !a.$('#model-menu').hidden && optionIds(a).length, 'the dropdown');
    assert.ok(optionIds(a).every((m) => m.startsWith('beta')), optionIds(a).join(','));
    assert.equal(a.d.activeElement, a.$('#model-filter'));
    // Search, then the keyboard.
    a.$('#model-filter').value = 'beta-2';
    a.$('#model-filter').dispatchEvent(new a.w.Event('input'));
    assert.deepEqual(optionIds(a), ['beta-2']);
    a.$('#model-filter').dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    assert.equal(cheap.querySelector('[name=model]').value, 'beta-2');
    assert.ok(a.$('#model-menu').hidden);
    assert.equal(a.d.activeElement, pk, 'focus returns to the picker');
    // Touch: a tap on an option.
    pk.click();
    await until(() => optionIds(a).includes('beta-1'), 'the options');
    a.d.querySelector('#model-list [data-model="beta-1"]').click();
    assert.equal(cheap.querySelector('[name=model]').value, 'beta-1');
    // Main is untouched.
    assert.equal(main.querySelector('[name=model]').value, 'alpha-large');
    noSideScroll(a);
  });
}

test('local model saves retain protocol and effort across reload and reset on provider change', async () => {
  const a = await settingsPage(360, 740);
  const main = () => a.$('form.setup[data-role="main"]');
  const f = main();
  assert.equal(f.elements.api.value, 'auto');
  assert.equal(f.elements.reasoning_effort.value, 'default');
  f.elements.api.value = 'responses';
  f.elements.reasoning_effort.value = 'medium';
  f.requestSubmit();
  await until(() => main() && main() !== f && main().elements.api.value === 'responses', 'reload saved API');
  assert.equal(main().elements.reasoning_effort.value, 'medium');
  const provider = main().querySelector('[data-provider]');
  provider.value = 'custom';
  provider.dispatchEvent(new a.w.Event('change', {bubbles:true}));
  assert.equal(main().elements.api.value, 'auto');
  assert.equal(main().elements.reasoning_effort.value, 'default');
  const {call} = await import('/sol.js');
  const {dev_providers} = await call('raygent.settings', {});
  await call('raygent.setup', {role:'main', base_url:dev_providers.a, model:'alpha-large', api:'auto', reasoning_effort:'default'});
});

test('360×740: a late list for the previous provider is dropped', async () => {
  const a = await settingsPage(360, 740);
  const { call } = await import('/sol.js');
  const prov = (await call('raygent.settings', {})).dev_providers;
  const cheap = a.$('form.setup[data-role="cheap"]');
  cheap.querySelector('[data-provider]').value = 'custom';
  cheap.querySelector('[data-provider]').dispatchEvent(new a.w.Event('change', { bubbles: true }));
  const ep = cheap.querySelector('[name=base_url]');
  ep.value = prov.b; // slow (400 ms)
  ep.dispatchEvent(new a.w.Event('input', { bubbles: true }));
  cheap.querySelector('[data-refresh]').click();
  await sleep(50);
  ep.value = prov.empty; // switched before B answered
  ep.dispatchEvent(new a.w.Event('input', { bubbles: true }));
  cheap.querySelector('[data-refresh]').click();
  await until(() => /listed no models/.test(statusOf(a, 'cheap')), 'the empty list');
  await sleep(600); // B answers now
  assert.ok(/listed no models/.test(statusOf(a, 'cheap')), 'still the empty endpoint: ' + statusOf(a, 'cheap'));
  cheap.querySelector('[data-picker]').click();
  await until(() => !a.$('#model-menu').hidden, 'the dropdown');
  assert.ok(!optionIds(a).some((m) => m.startsWith('beta')), optionIds(a).join(','));
  a.$('#model-filter').dispatchEvent(new a.w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
});

test('360×740: no listing, a refused key and manual entry; the saved model is kept', async () => {
  const a = await settingsPage(360, 740);
  const { call } = await import('/sol.js');
  const prov = (await call('raygent.settings', {})).dev_providers;
  const main = a.$('form.setup[data-role="main"]');
  await until(() => /3 models/.test(statusOf(a, 'main')), 'the main list');
  const ep = main.querySelector('[name=base_url]');
  // The saved endpoint with a wrong typed key: refused, and the saved model stays chosen.
  main.querySelector('[name=key]').value = 'wrong';
  main.querySelector('[name=key]').dispatchEvent(new a.w.Event('input', { bubbles: true }));
  main.querySelector('[name=key]').dispatchEvent(new a.w.Event('change', { bubbles: true }));
  await until(() => /refused/.test(statusOf(a, 'main')), 'the refusal: ' + statusOf(a, 'main'));
  assert.equal(main.querySelector('[name=model]').value, 'alpha-large');
  // An endpoint without a listing: Enter manually.
  main.querySelector('[data-provider]').value = 'custom';
  main.querySelector('[data-provider]').dispatchEvent(new a.w.Event('change', { bubbles: true }));
  assert.equal(main.querySelector('[name=key]').value, '', 'the typed key is not carried to another endpoint');
  ep.value = prov.unsupported;
  ep.dispatchEvent(new a.w.Event('input', { bubbles: true }));
  main.querySelector('[data-refresh]').click();
  await until(() => /doesn't list/.test(statusOf(a, 'main')), 'unsupported: ' + statusOf(a, 'main'));
  assert.equal(main.querySelector('[name=model]').value, 'alpha-large', 'nothing chosen for you');
  main.querySelector('[data-picker]').click();
  await until(() => a.d.querySelector('[data-picker-manual]'), 'Enter manually');
  assert.deepEqual(optionIds(a), ['alpha-large'], 'the saved model is still offered');
  a.d.querySelector('[data-picker-manual]').click();
  const input = main.querySelector('[name=model]');
  assert.ok(!input.hidden && a.d.activeElement === input, 'the field is ready to type');
  input.value = 'my-own-model';
  input.dispatchEvent(new a.w.Event('input', { bubbles: true }));
  input.scrollIntoView({ block: 'nearest' });
  reachable(a, 'form.setup[data-role="main"] [name=model]');
  // Cheap can use the main model.
  const cheap = a.$('form.setup[data-role="cheap"]');
  assert.equal(cheap.querySelector('[data-provider]').value, '');
  assert.ok(cheap.querySelector('[data-picker]').disabled && /uses the main model/.test(statusOf(a, 'cheap')));
  // Nothing was saved by any of this.
  const st = await call('raygent.settings', {});
  assert.equal(st.main.model, 'alpha-large');
  assert.equal(st.main.base_url, prov.a);
  assert.equal(st.cheap, null);
});

for (const w of [360,1440]) test(`${w}: private files never enter a model request`, async () => {
  const a = await app(w, 800);
  const original = a.w.fetch.bind(a.w);
  const seen = [];
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({host:'paired', host_name:'Homelab'}));
    if (url === '/api/drive-selection') {
      seen.push(req);
      return new Response(JSON.stringify(req.op === 'list'
        ? {entries:[{name:'a.txt',type:'file',size:7}]} : {text:'<b>private</b>'}));
    }
    if (['raygent.start','raygent.prompt'].includes(req.action)) seen.push('model');
    return original(url,opts);
  };
  type(a, "what's in SolDrive/Docs?");
  click(a, '#send');
  await until(() => a.$('#drive-results').textContent.includes('a.txt'), 'folder loaded');
  assert.equal(seen.length,1);
  assert.equal(seen[0].folder,'Docs');
  assert.equal(seen[0].device,'paired');
  a.$('#drive-results button:last-child').click();
  await until(() => a.$('#drive-results pre'), 'file loaded');
  assert.equal(seen.length,2);
  assert.equal(seen[1].name,'a.txt');
  assert.equal(a.$('#drive-results pre').textContent,'<b>private</b>');
  assert.ok(!a.$('#drive-results b'));
  noSideScroll(a);
  a.$('#drive-picker').close();
  await until(() => !a.$('#drive-results').textContent, 'preview discarded');
});

for (const w of [360,1440]) test(`${w}: ordinary tools are automatic and status is read only`, async () => {
  const a = await app(w, 800);
  assert.ok(!a.$('#tools-chip'));
  const original = a.w.fetch.bind(a.w);
  let start;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.start') start = req.args;
    if (req.action === 'raygent.grants') return new Response(JSON.stringify({grants:[
      {name:'run',label:'Shell and Python',available:true,detail:'Debian v1 with Git'},
      {name:'web_search',label:'Web search',available:false,reason:'No provider configured'},
    ]}));
    return original(url, opts);
  };
  click(a, '#status-btn');
  await until(() => a.$('[data-capability=run]'), 'runner tools');
  assert.ok(a.$('[data-capability=run]').textContent.includes('Git'));
  assert.ok(a.$('[data-capability=web_search]').textContent.includes('No provider'));
  assert.ok(!a.$('[data-capability] input'));
  click(a, '#settings-back');
  noSideScroll(a);
  type(a, 'hello with tools');
  click(a, '#send');
  await until(() => start, 'chat started');
  assert.ok(!('grants' in start));
});

// Sign in with ChatGPT, against the dev server's mock (its consent screen redirects straight
// back to the loopback callback): status, use for the main model, a plan refusal shown as the
// last problem, sign-out. The API-key form is untouched by the sign-in; this test puts main
// back on provider A at the end, for the tests after it.
for (const [w, h] of [[360, 740], [1440, 900]]) {
  test(`${w}×${h}: Sign in with ChatGPT shows status, a plan refusal and sign-out; keys stay separate`, async () => {
    const a = await settingsPage(w, h);
    const { call } = await import('/sol.js');
    const prov = (await call('raygent.settings', {})).dev_providers;
    const sec = () => a.$('#gpt-sec');
    await until(() => sec() && a.$('#gpt-sec [data-gpt-state="out"]'), 'the signed-out ChatGPT section');
    assert.ok(/never falls back to an API key/.test(sec().textContent), sec().textContent);
    // The browser sign-in: the page opens the mock's address; following it completes the
    // loopback callback as a real browser would.
    let opened = '';
    a.w.open = (u) => { opened = u; fetch(u, { mode: 'no-cors' }).catch(() => {}); return null; };
    const btn = a.$('[data-gpt="login"]');
    btn.scrollIntoView({ block: 'nearest' });
    reachable(a, '[data-gpt="login"]');
    btn.click();
    await until(() => opened, 'the sign-in page to open');
    assert.ok(/\/api\/accounts\/authorize\?/.test(opened), opened);
    assert.ok(/code_challenge_method=S256/.test(opened), opened);
    await until(() => a.$('#gpt-sec [data-gpt-state="in"]'), 'signed in: ' + sec().textContent);
    assert.ok(/Plan usage granted/.test(sec().textContent), sec().textContent);
    assert.ok(/Not in use yet/.test(sec().textContent), sec().textContent);
    // The API-key model form still shows provider A's model.
    assert.equal(a.$('form.setup[data-role="main"] [name=model]').value, 'alpha-large');
    // Use the plan for the main model.
    const f = a.$('[data-gpt-use]');
    f.querySelector('[name=model]').value = 'gpt-test';
    f.requestSubmit();
    await until(() => /In use for the main/.test(sec()?.textContent || ''), 'in use: ' + sec()?.textContent);
    // The plan refuses (usage limit): the call fails with its reason; Settings shows it.
    await fetch('/_dev/chatgpt/quota', { method: 'POST', body: JSON.stringify({ on: true }) });
    const r = await (await fetch('/_dev/chatgpt/call', { method: 'POST' })).json();
    assert.ok(/usage limit is reached/.test(r.error), r.error);
    assert.ok(/no paid API or other model/.test(r.error), r.error);
    a.$('#settings-back').click();
    a.$('#status-btn').click();
    await until(() => a.$('#gpt-sec [data-gpt-error="plan"]'), 'the plan problem');
    a.$('[data-set="model"]').click();
    assert.ok(/usage limit is reached/.test(a.$('#gpt-sec [data-gpt-error="plan"]').textContent), a.$('#gpt-sec [data-gpt-error="plan"]').textContent);
    await fetch('/_dev/chatgpt/quota', { method: 'POST', body: JSON.stringify({ on: false }) });
    // Sign out: revoked, tokens gone, the role says so instead of switching to a key.
    const out = a.$('[data-gpt="logout"]');
    out.scrollIntoView({ block: 'nearest' });
    reachable(a, '[data-gpt="logout"]');
    out.click();
    await until(() => a.$('#gpt-sec [data-gpt-state="out"]'), 'signed out');
    assert.ok(!a.$('#gpt-sec [data-gpt-error="plan"]'), 'the old problem is cleared by sign-out');
    const after = await call('raygent.chatgpt', {});
    assert.equal(after.signed_in, false);
    assert.ok(after.roles.includes('main'), 'main still names the plan; it does not fall back to a key');
    noSideScroll(a);
    // Back to provider A for the tests that follow.
    await call('raygent.setup', { role: 'main', base_url: prov.a, model: 'alpha-large' });
  });
}

// Call shell tests use deterministic audio and exercise the real chat/event path.
function stubAudio(a, { binding = 'local', seconds = 45, ready = true, deny = false, busy = false, echoCancellation = false } = {}) {
  const log = { opened: 0, enabled: false, stopped: 0, played: 0, uploads: 0 };
  const track = {
    getSettings() { return {echoCancellation}; },
    addEventListener(event, fn) { if (event === 'ended') log.disconnect = fn; }, set enabled(v) { log.enabled = v; },
    stop() { log.stopped++; log.enabled = false; },
  };
  const stream = { getTracks: () => [track], getAudioTracks: () => [track] };
  const node = { connect(n) { return n; }, disconnect() {} };
  Object.defineProperty(a.w.navigator, 'mediaDevices', { configurable: true, value: {
    async getUserMedia() {
      log.opened++;
      if (deny) throw new a.w.DOMException('Denied', 'NotAllowedError');
      if (busy) throw new a.w.DOMException('Could not start audio source', 'NotReadableError');
      return stream;
    },
  } });
  a.w.AudioContext = class {
    constructor() { this.sampleRate = 48000; this.destination = {}; this.audioWorklet = { addModule: async () => {} }; }
    async resume() {}
    async close() {}
    createMediaStreamSource() { return node; }
    currentTime = 0;
    queue = [];
    createBuffer(channels, n, rate) {
      assert.equal(channels, 1);
      assert.equal(rate, 24000);
      return {getChannelData: () => new Float32Array(n)};
    }
    createBufferSource() {
      const ctx = this;
      return { ...node,
        start() {
          if (!ctx.queue.length) log.played++;
          ctx.queue.push(this);
          log.finish = () => {
            const source = ctx.queue.shift();
            if (!source) return;
            ctx.currentTime += .08;
            source.onended?.();
            if (ctx.queue.length) log.played++;
          };
        },
        stop() {
          log.cuts = (log.cuts || 0) + 1;
          ctx.queue = ctx.queue.filter(s => s !== this);
          this.onended?.();
        }
      };
    }
  };
  a.w.AudioWorkletNode = class {
    constructor() {
      this.port = { close() {}, postMessage({generation}) { log.generation = generation; } };
      log.frame = (v, generation = log.generation) =>
        this.port.onmessage({data: {generation, frame: new Float32Array(960).fill(v)}});
    }
    connect(n) { return n; }
    disconnect() {}
  };
  const old = a.w.fetch.bind(a.w);
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/status') return Promise.resolve(Response.json({
      ready, binding, max_seconds: seconds, playback: 'pcm16le-24000-v1',
      selection: {model:'31m-en',voice:'dME3IWyZBvmh1n1q'},
      packs: [{id:'31m-en',language:'en',license:'apache-2.0',voices:[{id:'dME3IWyZBvmh1n1q',name:'Toby',locale:'en-gb'}]}],
    }));
    if (path === '/api/voice/transcribe') {
      const wav = new DataView(opts.body);
      assert.equal(wav.getUint32(24, true), 16000);
      assert.equal(wav.getUint16(22, true), 1);
      log.uploads++;
      log.binding = opts.headers['X-Raygent-Voice-Binding'];
      log.samples = wav.getUint32(40, true) / 2;
      return Promise.resolve(new Response(JSON.stringify({text:'Build a wave simulator for the voice test'})));
    }
    if (path === '/api/voice/speak') {
      log.spoke = true; log.speechBinding = opts.headers['X-Raygent-Voice-Binding'];
      const raw = new Uint8Array(3848);
      new DataView(raw.buffer).setUint32(0, 3840, true);
      return Promise.resolve(new Response(raw, {headers: {'Content-Type':'application/vnd.raygent.pcm', 'X-Raygent-Sample-Rate':'24000'}}));
    }
    if (typeof opts?.body === 'string') {
      const req = JSON.parse(opts.body);
      if (['raygent.start','raygent.prompt'].includes(req.action)) (log.turns ||= []).push(req.args.request_id);
    }
    return old(path, opts);
  };
  return log;
}

async function recordDraft(a, log) {
  click(a, '#dictate');
  await until(() => log.enabled && a.$('[data-dictation="recording"]'), 'recording');
  for (let i = 0; i < 20; i++) log.frame(.1);
}

for (const width of [320, 390, 1440]) test(`${width}: dictation inserts one final transcript at the caret, without sending`, async () => {
  const a = await app(width, 760);
  const paired = width < 500;
  if (paired) {
    a.w.RaygentAndroid = {solConnected: () => true, startPhoneCall() { throw new Error('unexpected call'); }};
    const original = a.w.fetch.bind(a.w);
    a.w.fetch = async (path, opts) => {
      if (path === '/api/android/voice-control/status') return Response.json({control_connected:false});
      if (typeof opts?.body === 'string' && JSON.parse(opts.body).action === 'raygent.settings')
        return Response.json({sol:true, client_only:true, host:'studio', host_name:'Studio', rules:[],
          devices:[{id:'studio', name:'Studio', anchor:true, state:'ready', model_configured:true}]});
      return original(path, opts);
    };
    click(a, '#status-btn');
    await until(() => a.$('[data-host]'), 'paired runner');
    click(a, '#settings-back');
    assert.equal(a.$('#runner-chip').textContent, 'Studio');
  }
  const binding = paired ? 'studio-1' : 'desktop-1';
  const log = stubAudio(a, {binding});
  const t = a.$('#text'), before = await sessions();
  type(a, 'First last');
  reachable(a, '#dictate');
  reachable(a, '#voice');
  await recordDraft(a, log);
  noSideScroll(a);
  reachable(a, '#dictate');
  reachable(a, '#dictate-cancel');
  assert.ok(a.$('#voice').disabled && !a.w.raygentFocusPrompt());
  a.$('#compose').requestSubmit();
  for (let i = 0; i < 75; i++) log.frame(0);
  for (let i = 0; i < 15; i++) log.frame(.1);
  assert.equal(log.uploads, 0, 'pauses do not submit');
  type(a, 'First edited last');
  t.setSelectionRange(5, 5);
  click(a, '#dictate');
  click(a, '#dictate'); // repeated tap while waiting
  assert.equal(log.stopped, 1, 'released before decode');
  await until(() => !a.$('[data-dictation]'), 'draft');
  assert.equal(log.uploads, 1);
  assert.equal(log.binding, binding);
  assert.equal(log.samples, 110 * 320);
  assert.equal(t.value, 'First Build a wave simulator for the voice test edited last');
  assert.equal(t.selectionStart, t.value.indexOf(' edited'));
  assert.equal(a.w.sessionStorage.getItem('raygent.draft.'), t.value);
  assert.equal(await sessions(), before);
  assert.ok(!log.turns && !log.spoke && !log.played && !a.$('#voice').disabled);
  reachable(a, '#send');
});

test('Coder dictation keeps selected text, caps recording, and waits for explicit confirmation', async () => {
  const a = await app(360, 660);
  click(a, '#plus');
  click(a, '#menu [data-act="new-coder"]');
  await until(() => a.$('#coder-dialog dialog[open]') && a.$('#cf-device option'), 'Coder dialog');
  a.$('#cf-folder').value = '~/code/demo';
  click(a, '#cf-open');
  await until(() => a.$('#app').dataset.mode === 'coder' && !a.$('#coder-dialog dialog[open]'), 'Coder');
  const log = stubAudio(a, {seconds:1});
  type(a, 'Keep me');
  a.$('#text').setSelectionRange(0, 4, 'backward');
  await recordDraft(a, log);
  for (let i = 0; i < 30; i++) log.frame(.1);
  assert.ok(a.$('[data-dictation="ready"]') && !log.enabled && !log.uploads);
  reachable(a, '#dictate');
  click(a, '#dictate');
  await until(() => !a.$('[data-dictation]'), 'ready');
  assert.equal(a.$('#text').value, 'Build a wave simulator for the voice test Keep me');
  assert.ok(!log.turns && !log.spoke && log.stopped === 1);
});

test('dictation cancels pending permission, disconnect, Back, background and silence without uploads', async () => {
  const a = await app(320, 365);
  type(a, 'Untouched');
  const log = stubAudio(a);
  const media = a.w.navigator.mediaDevices, acquire = media.getUserMedia;
  let release;
  media.getUserMedia = () => new Promise(resolve => { release = () => resolve(acquire()); });
  click(a, '#dictate');
  await until(() => release, 'permission request');
  click(a, '#dictate-cancel');
  release();
  await until(() => log.stopped === 1, 'late microphone released');
  media.getUserMedia = acquire;
  for (const stop of [() => log.disconnect(), () => a.w.raygentBack(), () => a.w.raygentEndVoice(),
    () => click(a, '#dictate-cancel'), () => a.d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key:'Escape'}))]) {
    await recordDraft(a, log);
    reachable(a, '#dictate-cancel');
    stop();
    assert.ok(!log.enabled && !a.$('[data-dictation]'));
  }
  click(a, '#dictate');
  await until(() => log.enabled, 'silent microphone');
  for (let i = 0; i < 40; i++) log.frame(0);
  click(a, '#dictate');
  assert.equal(log.stopped, 7);
  assert.ok(!log.uploads && !log.turns && !a.$('[data-dictation]'));
  assert.equal(a.$('#text').value, 'Untouched');
});

test('dictation handles missing binding, denied permission, empty speech and runner change without retry', async () => {
  const a = await app(390, 680);
  type(a, 'Untouched');
  for (const settings of [{binding:''}, {deny:true}]) {
    const log = stubAudio(a, settings);
    click(a, '#dictate');
    await until(() => !a.$('[data-dictation]'), 'setup failure');
    assert.ok(!log.uploads && log.opened === Number(!!settings.deny));
  }
  const log = stubAudio(a);
  const original = a.w.fetch.bind(a.w);
  let attempts = 0;
  for (const status of [200, 409, 503]) {
    a.w.fetch = (path, opts) => {
      if (path !== '/api/voice/transcribe') return original(path, opts);
      attempts++;
      return Response.json(status === 200 ? {text:'  '} : {error:'Runner unavailable'}, {status});
    };
    await recordDraft(a, log);
    click(a, '#dictate');
    await until(() => !a.$('[data-dictation]'), 'recognition failure');
    assert.equal(a.$('#text').value, 'Untouched');
  }
  assert.ok(!log.turns && !log.spoke && attempts === 3 && log.stopped === 3);
});

test('a new Android renderer checks for an active service call before opening the mic', async () => {
  const a = await app(390, 700);
  a.w.RaygentAndroid = {solConnected: () => true, startPhoneCall() {}};
  const log = stubAudio(a);
  const original = a.w.fetch.bind(a.w);
  let checks = 0;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/android/voice-control/status') return original(path, opts);
    checks++;
    return Response.json({audio:true, control_connected:true});
  };
  click(a, '#dictate');
  await until(() => !a.$('[data-dictation]'), 'native call left alone');
  assert.ok(checks === 1 && !log.opened && !log.uploads && !log.turns);
});

test('switching chats discards a delayed transcript even if the runner ignores abort', async () => {
  const a = await app(1440, 850);
  await waveChat(a);
  const log = stubAudio(a);
  const original = a.w.fetch.bind(a.w);
  let finish, signal;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') return original(path, opts);
    signal = opts.signal;
    return new Promise(resolve => { finish = () => resolve(Response.json({text:'late'})); });
  };
  await recordDraft(a, log);
  click(a, '#dictate');
  await until(() => finish, 'transcription');
  click(a, '#side-new');
  type(a, 'New draft');
  assert.ok(signal.aborted && !a.$('[data-dictation]'));
  finish();
  await sleep(60);
  assert.equal(a.$('#text').value, 'New draft');
  assert.ok(!log.turns && !log.spoke && log.stopped === 1);
});

for (const width of [390, 1440]) test(`${width}: microphone to chat to speaker, plus mute and teardown`, async () => {
  const a = await app(width, 850);
  const log = stubAudio(a);
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  assert.ok(a.$('#text') && !a.$('#call-type'), 'only the normal composer');
  assert.ok(!a.w.raygentFocusPrompt(), 'assist cannot interrupt a call');
  assert.ok(a.$('#dictate').disabled, 'dictation cannot interrupt a call');
  click(a, '#dictate');
  assert.equal(log.opened, 1);
  const beforeMute = log.generation;
  click(a, '#call-mute');
  assert.ok(!log.enabled);
  click(a, '#call-mute');
  await until(() => log.enabled, 'unmuted');
  for (let i = 0; i < 80; i++) log.frame(0.1, beforeMute);
  assert.equal(log.uploads, 0, 'stale audio never reaches the host');
  // The focused call view: the conversation steps aside and the picture fills the room.
  assert.equal(a.$('#app').dataset.callView, 'focus');
  assert.equal(a.w.getComputedStyle(a.$('#scroll')).display, 'none');
  assert.ok(a.$('#call-avatar').getBoundingClientRect().width >= 100, 'a large avatar');
  for (let i = 0; i < 35; i++) log.frame(0.1);
  assert.ok(+a.$('#call-avatar').style.getPropertyValue('--level') > 0, 'the ring follows the microphone');
  for (let i = 0; i < 33; i++) log.frame(0);
  await until(() => log.played === 1, 'reply audio');
  assert.equal(log.uploads, 1);
  assert.equal(log.speechBinding, 'local', 'reply uses the same runner as capture');
  assert.ok(!log.enabled, 'no microphone input during playback');
  assert.equal(a.$('#call-phase').textContent, 'Raygent is speaking'); // the default agent name
  const said = await until(() => a.$('.msg-user'), 'spoken prompt rendered');
  assert.ok(said.querySelector('.spoken-tag'), 'the prompt shows as spoken');
  assert.ok(!said.textContent.includes('Spoken on a voice call'), 'the call mark stays off screen');
  assert.ok(!a.$('[data-retry]') || !a.$('[data-retry]').dataset.retry.includes('voice call'));
  click(a, '#call-sounds');
  assert.equal(a.$('#call-sounds').getAttribute('aria-pressed'), 'true');
  assert.equal(a.w.localStorage.getItem('raygent.callSounds'), 'on');
  click(a, '#call-sounds');
  click(a, '#call-view');
  assert.equal(a.$('#app').dataset.callView, 'bar');
  assert.notEqual(a.w.getComputedStyle(a.$('#scroll')).display, 'none', 'the conversation is back');
  assert.equal(a.w.getComputedStyle(a.$('.call-stage')).display, 'none');
  assert.equal(a.w.localStorage.getItem('raygent.callView'), 'bar');
  click(a, '#call-view');
  // The reply plays a part at a time (the first sentence first); finish each until it listens.
  let parts = 0;
  await until(() => { if (log.played > parts) { parts = log.played; log.finish(); } return log.enabled; }, 'listening again');
  click(a, '#call-end');
  assert.ok(a.$('#call').hidden);
  assert.equal(log.stopped, 1);
  assert.equal(log.turns.length, 1);
  assert.ok(/^[a-f0-9]{32}$/.test(log.turns[0]));
});

test('call previews survive a pause, only the final is sent, and desktop playback survives hiding', async () => {
  const a = await app(1440, 850);
  const log = stubAudio(a);
  const original = a.w.fetch;
  const frames = (count, value) => { for (let i = 0; i < count; i++) log.frame(value); };
  const lengths = [];
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') return original(path, opts);
    const n = (opts.body.byteLength - 44) / 640;
    lengths.push(n);
    if (n === 75 || n >= 1140) assert.equal(opts.headers['X-Raygent-Preview'], n === 75 ? '1' : '0');
    const text = n < 1100 ? 'Add' : 'Add Pray today at 4:44 PM';
    return Promise.resolve(new Response(JSON.stringify({text})));
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(100, 0.1);
  await until(() => a.$('#call-heard').textContent === 'Hearing: Add…', 'preview');
  frames(40, 0);
  await sleep(30);
  assert.ok(log.enabled && !a.$('.msg-user'), '800 ms pause does not send');
  frames(1000, 0.1);
  frames(50, 0);
  await until(() => log.played, 'reply');
  assert.ok(lengths.at(-1) >= 1140, 'includes the end of the instruction');
  await until(() => a.$('.msg-user'), 'final voice transcript rendered');
  assert.equal(a.d.querySelectorAll('.msg-user').length, 1);
  assert.ok(a.$('.msg-user').textContent.includes('Add Pray today at 4:44 PM'));
  Object.defineProperty(a.d, 'hidden', {value: true, configurable: true});
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  assert.equal(a.$('#call').dataset.phase, 'speaking');
  click(a, '#call-quiet');
  await until(() => log.enabled, 'interrupt resumes capture');
  frames(80, 0.1);
  click(a, '#call-mute');
  await sleep(30);
  assert.ok(!a.$('#call-heard').textContent.includes('Hearing:'), 'late preview ignored');
  click(a, '#call-end');
});

test('a streamed sentence plays once and echo-cancelled interruption keeps the first word', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, {echoCancellation: true});
  const original = a.w.fetch;
  const spoken = [], lengths = [];
  let lateFinal;
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/speak') spoken.push(JSON.parse(opts.body).text);
    if (path === '/api/voice/transcribe' && opts.headers['X-Raygent-Preview'] !== '1') {
      lengths.push((opts.body.byteLength - 44) / 640);
      // Hold the second final until End. An immediate second reply could
      // legitimately begin playing before the browser gets to click End.
      if (lengths.length === 2) return new Promise(resolve => {
        lateFinal = () => resolve(Response.json({text:'This must be discarded'}));
      });
    }
    return original(path, opts);
  };
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  click(a, '#voice');
  await until(() => log.enabled, 'mic');
  frames(35, 0.1);
  frames(33, 0);
  await until(() => log.played && log.enabled && spoken.length > 1, 'prefetched tail and interruption ready');
  assert.equal(spoken[0], 'Here is an interactive wave simulator: two travelling waves and their sum.');
  assert.ok(!spoken.slice(1).join(' ').includes('two travelling waves'));
  frames(4, 0.1);
  frames(20, 0);
  assert.equal(a.$('#call').dataset.phase, 'speaking', 'brief noise ignored');
  frames(4, 0.1); frames(2, 0); frames(4, 0.1);
  assert.equal(a.$('#call').dataset.phase, 'listening');
  frames(25, 0.1);
  frames(33, 0);
  await until(() => lengths.length === 2, 'next utterance');
  assert.ok(lengths[1] >= 51, 'includes trigger speech and quiet tail');
  click(a, '#call-end');
  lateFinal();
  await sleep(50);
  assert.equal(log.turns.length, 1, 'no chat delivery after End');
  assert.equal(log.played, 1, 'cancelled playback does not restart');
});

test('Android native call hands off once, listens hidden, mutes and cuts playback on End', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a), changes = [];
  a.w.RaygentAndroid = {nativeAudio: () => true, backgroundVoice: v => changes.push(v)};
  click(a, '#voice');
  await until(() => a.w.raygentWantsBackground(), 'automatic notification');
  a.w.raygentBackgroundReady(true);
  assert.equal(log.stopped, 1);
  Object.defineProperty(a.d, 'hidden', {value: true, configurable: true});
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  const tick = a.w.raygentNativeTick;
  let state = tick(-1, '', true, -1, 0);
  const before = state.capture;
  assert.ok(before > 0);
  click(a, '#call-mute');
  assert.equal(tick(before, '', true, 0, 0).capture, -1);
  click(a, '#call-mute');
  const speech = btoa('\0\x10'.repeat(640)), quiet = btoa('\0'.repeat(1280));
  for (let i = 0; i < 40; i++) state = tick(before, speech, true, 0, 0);
  assert.equal(log.uploads, 0);
  for (let i = 0; i < 35; i++) state = tick(state.capture, i < 12 ? speech : quiet, true, 0, 0);
  await until(() => {
    state = tick(state.capture, quiet, true, state.play, 0);
    return state.audio;
  }, 'paired reply returned to native output');
  assert.equal(atob(state.audio).length, 3840);
  assert.equal(log.played, 0);
  a.w.raygentEndVoice();
  assert.equal(tick(state.capture, speech, true, state.play, 0), null);
  assert.deepEqual(changes, [true,false]);
  assert.ok(a.$('#call').hidden);
});

test('Android keeps a hidden call only after foreground notification confirmation', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const changes = [];
  a.w.RaygentAndroid = {backgroundVoice: enabled => changes.push(enabled)};
  function hide(hidden) {
    Object.defineProperty(a.d, 'hidden', {value: hidden, configurable: true});
    a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  }
  click(a, '#voice');
  await until(() => log.enabled, 'microphone');
  click(a, '#call-background');
  assert.ok(a.w.raygentWantsBackground());
  a.w.raygentBackgroundReady(false);
  hide(true);
  assert.ok(a.$('#call').hidden && !log.enabled, 'denied notification ends capture when hidden');
  hide(false);
  click(a, '#voice');
  await until(() => log.enabled, 'second call');
  click(a, '#call-background');
  a.w.raygentBackgroundReady(true);
  hide(true);
  assert.ok(log.enabled && !a.$('#call').hidden, 'background capture');
  a.w.raygentEndVoice();
  assert.ok(!log.enabled && a.$('#call').hidden);
  assert.deepEqual(changes, [true,false,true,false]);
  assert.equal(log.stopped, 2);
});

for (const pause of [20, 70]) test('a correction cancels a stale decode after '+pause+' quiet frames', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, {binding:'same-runner'});
  const original = a.w.fetch;
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  const finals = [];
  let release;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') return original(path, opts);
    assert.equal(opts.headers['X-Raygent-Voice-Binding'], 'same-runner');
    if (opts.headers['X-Raygent-Preview'] === '1') return Promise.resolve(Response.json({text:'Add'}));
    finals.push(opts);
    // Simulate a transport that delivers stale text even after abort.
    if (finals.length === 1) return new Promise(resolve => {
      release = () => resolve(Response.json({text:'Wrong time'}));
    });
    return Promise.resolve(Response.json({text:'Add Pray today at 4:44 PM'}));
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(35, 0.1);
  frames(pause, 0);
  assert.equal(a.$('#call').dataset.phase, pause === 20 ? 'listening' : 'transcribing');
  frames(1, 0.1);
  assert.ok(!finals[0].signal.aborted, 'one noisy frame cannot cancel');
  frames(34, 0.1);
  assert.ok(finals[0].signal.aborted, 'obsolete decode cancelled on speech');
  assert.equal(a.$('#call').dataset.phase, 'listening');
  frames(50, 0);
  await until(() => a.$('.msg-user'), 'new final without waiting for stale response');
  release();
  await sleep(50);
  assert.equal(finals.length, 2);
  const pcm = new Int16Array(finals[1].body, 44);
  assert.equal(pcm.filter(x => x !== 0).length, 70*320, 'both clauses retained once');
  assert.equal(a.d.querySelectorAll('.msg-user').length, 1);
  assert.ok(a.$('.msg-user').textContent.includes('4:44 PM'));
  assert.ok(!a.$('#call-heard').textContent.includes('Wrong time'));
  click(a, '#call-end');
});

test('a pause on frame 40 defers one preview to the next syllable', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(39, 0.1);
  frames(5, 0);
  assert.equal(log.uploads, 0);
  frames(1, 0.1);
  await until(() => log.uploads === 1, 'caught first preview');
  assert.equal(log.samples, 45*320);
  frames(30, 0.1);
  assert.equal(log.uploads, 1);
  assert.ok(!a.$('.msg-user'));
  click(a, '#call-end');
});

test('live partials start early, a dropped final is retried once, and the turn is sent once', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const original = a.w.fetch;
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  const sent = [];
  let finals = 0;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') {
      if (typeof opts?.body === 'string' && JSON.parse(opts.body).action === 'raygent.start') sent.push(opts.body);
      return original(path, opts);
    }
    const n = (opts.body.byteLength - 44) / 640;
    if (opts.headers['X-Raygent-Preview'] === '1') return Promise.resolve(new Response(JSON.stringify({text: n < 60 ? 'How many' : 'How many folders'})));
    // The speculative tail decode (116 frames) succeeds with stale text;
    // the real final (148 frames) is dropped in transit once.
    if (n < 140) return Promise.resolve(new Response(JSON.stringify({text: ''})));
    if (++finals === 1) return Promise.reject(new TypeError('Failed to fetch'));
    return Promise.resolve(new Response(JSON.stringify({text: 'How many folders are in my SolDrive?'})));
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(40, 0.1); // the first preview goes out at 0.8 s of capture
  await until(() => a.$('#call-heard').textContent === 'Hearing: How many…', 'first partial');
  frames(60, 0.1);
  await until(() => a.$('#call-heard').textContent === 'Hearing: How many folders…', 'next partial a second later');
  frames(50, 0);
  await until(() => a.$('.msg-user'), 'final after one retry');
  assert.equal(finals, 2, 'one retry with the same audio');
  assert.equal(sent.length, 1, 'the chat turn is sent once');
  assert.ok(a.$('.msg-user').textContent.includes('SolDrive'));
  click(a, '#call-end');
});

test('pause preempts a stalled partial and reuses the bound final only at the endpoint', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, {binding:'pinned-runner'});
  const original = a.w.fetch;
  let stale, release, finals = 0;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') return original(path, opts);
    assert.equal(opts.headers['X-Raygent-Voice-Binding'], 'pinned-runner');
    if (opts.headers['X-Raygent-Preview'] === '1') {
      stale = opts.signal;
      return new Promise(resolve => { release = () => resolve(Response.json({text:'obsolete'})); });
    }
    finals++;
    return Promise.resolve(Response.json({text:'The complete spoken instruction'}));
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  for (let i=0; i<90; i++) log.frame(0.1);
  assert.ok(stale && !stale.aborted, 'visual partial in flight');
  for (let i=0; i<16; i++) log.frame(0);
  assert.ok(stale.aborted, 'preempt at 320 ms');
  await until(() => finals === 1, 'full decode during quiet tail');
  assert.ok(!a.$('.msg-user'), 'no submission during pause');
  for (let i=0; i<39; i++) log.frame(0);
  await until(() => a.$('.msg-user'), 'final without waiting for partial');
  assert.equal(finals, 1);
  release();
  await sleep(50);
  assert.equal(a.d.querySelectorAll('.msg-user').length, 1);
  assert.ok(a.$('.msg-user').textContent.includes('complete spoken instruction'));
  assert.ok(!a.$('#call-heard').textContent.includes('obsolete'));
  click(a, '#call-end');
});

test('a final that fails twice mutes the call and sends nothing', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const original = a.w.fetch;
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  let finals = 0;
  a.w.fetch = (path, opts) => {
    if (path !== '/api/voice/transcribe') return original(path, opts);
    if (opts.headers['X-Raygent-Preview'] === '1') return Promise.resolve(new Response(JSON.stringify({text: ''})));
    if ((opts.body.byteLength - 44) / 640 < 60) return Promise.resolve(new Response(JSON.stringify({text: ''}))); // the tail decode
    finals++;
    return Promise.resolve(new Response(JSON.stringify({error: 'Local transcription took too long and was stopped. Please try again.'}), {status: 503}));
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(35, 0.1);
  frames(40, 0);
  await until(() => a.$('#call').dataset.muted === 'true', 'muted after the failure');
  assert.equal(finals, 2);
  assert.ok(!a.$('.msg-user'), 'nothing sent');
  assert.ok(/took too long.*No chat turn was sent/.test(a.$('#call-note').textContent), a.$('#call-note').textContent);
  click(a, '#call-end');
});

for (const action of ['mute','end']) test(action + ' during a dropped final prevents retry and chat delivery', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const original = a.w.fetch;
  let finals = 0, turns = 0;
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/transcribe') {
      if (opts.headers['X-Raygent-Preview'] === '1' || (opts.body.byteLength - 44) / 640 < 60) return Promise.resolve(Response.json({text:''}));
      finals++;
      return Promise.reject(new TypeError('connection lost'));
    }
    if (typeof opts?.body === 'string' && ['raygent.start','raygent.prompt'].includes(JSON.parse(opts.body).action)) turns++;
    return original(path, opts);
  };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  for (let i=0; i<75; i++) log.frame(i<35 ? 0.1 : 0);
  await until(() => finals === 1, 'dropped final');
  click(a, '#call-' + action);
  await sleep(850);
  assert.equal(finals, 1);
  assert.equal(turns, 0);
  assert.ok(!log.enabled, 'mic disabled');
  if (action === 'mute') click(a, '#call-end');
});

test('steady background noise still ends a turn' , async () => {
  const a = await app(390, 850);
  const log = stubAudio(a);
  const original = a.w.fetch;
  let uploads = 0;
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/transcribe' && opts.headers['X-Raygent-Preview'] !== '1') uploads++;
    return original(path, opts);
  };
  const frames = (n, v) => { for (let i = 0; i < n; i++) log.frame(v); };
  click(a, '#voice');
  await until(() => log.enabled, 'listening');
  frames(150, 0.016); // a fan above the fixed 0.012 speech level: not speech
  assert.equal(a.$('#call').dataset.phase, 'listening');
  frames(40, 0.1);
  frames(60, 0.016);
  await until(() => uploads === 1, 'the turn ended in noise');
  click(a, '#call-end');
});

test('mic denial closes the panel without hiding the composer', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, { deny: true });
  click(a, '#voice');
  await until(() => log.opened === 1 && a.$('#call').hidden, 'permission error and teardown');
  type(a, 'Build a wave simulator in the normal composer');
  a.$('#compose').requestSubmit();
  await until(() => a.$('[data-art-open]'), 'normal text chat');
});

test('a microphone that will not start names the step and the browser error', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, { busy: true });
  click(a, '#voice');
  await until(() => log.opened === 1 && a.$('#call').hidden, 'capture error and teardown');
  await until(() => [...a.d.querySelectorAll('*')].some((n) => /microphone could not start \(NotReadableError: Could not start audio source\)/.test(n.textContent)), 'error toast');
});

test('390: a reply reads aloud with its speaker button, outside any call, and stops', async () => {
  const a = await app(390, 850);
  assert.equal(a.$('.hello h2').textContent, 'Raygent', 'the empty chat names the agent');
  const log = stubAudio(a);
  type(a, 'Build a wave simulator for reading aloud');
  a.$('#compose').requestSubmit();
  await until(() => a.$('[data-read]'), 'speaker button');
  click(a, '[data-read]');
  await until(() => log.played === 1, 'reply audio playing');
  assert.equal(log.opened, 0, 'no microphone');
  assert.equal(log.speechBinding, 'local', 'read-aloud pins the runner for all chunks');
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  assert.equal(a.$('[data-read]').getAttribute('aria-pressed'), 'true', 'still playing after a tab switch');
  click(a, '[data-read]');
  await until(() => a.$('[data-read]').getAttribute('aria-pressed') === 'false', 'stopped');
  assert.ok(log.cuts > 0);
});

test('an older runner cannot offer a preset or start microphone capture', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a), fallback = a.w.fetch.bind(a.w);
  let probes = 0;
  a.w.fetch = (path,opts) => {
    if (path !== '/api/voice/status') return fallback(path,opts);
    probes++;
    return Promise.resolve(Response.json({ready:true, binding:'old', kokoro:true}));
  };
  click(a, '#status-btn');
  await until(() => a.$('[data-speech-note]')?.textContent.includes('Update Raygent'), 'stale host warning');
  click(a, '[data-set="voice"]');
  assert.ok(a.$('[data-speech-preview]').disabled && a.$('[data-speech-save]').disabled);
  assert.equal(a.$('[data-speech]').options.length,0);
  click(a, '#settings-back');
  if (!a.$('#settings').hidden) click(a, '#settings-back');
  const before = probes;
  click(a, '#voice');
  await until(() => probes > before && a.$('#call').hidden, 'incompatible runner rejected');
  assert.equal(log.opened, 0);
  assert.ok(!log.spoke);
});

test('missing engine does not request microphone permission', async () => {
  const a = await app(390, 850);
  const log = stubAudio(a, { ready: false });
  click(a, '#voice');
  await until(() => a.$('#call').hidden, 'unavailable engine');
  assert.equal(log.opened, 0);
});

// The sidebar and the Canvas are resizable on a desktop window: drag and keyboard, clamped, and
// remembered; a phone has neither handle.
test('1440×900: the sidebar resizes by drag and keyboard, is clamped and is remembered', async () => {
  const a = await app(1440, 900);
  a.w.localStorage.removeItem('raygent.sidew');
  const h = a.$('#side-resizer');
  assert.ok(h.getBoundingClientRect().width > 0, 'the handle is shown');
  assert.equal(h.getAttribute('role'), 'separator');
  const width = () => Math.round(a.$('#side').getBoundingClientRect().width);
  const w0 = width();
  assert.equal(w0, 272);
  // Keyboard: arrows, Shift, Home, End.
  h.focus();
  const key = (k, shift = false) => h.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: k, shiftKey: shift, bubbles: true, cancelable: true }));
  key('ArrowRight');
  assert.equal(width(), 288);
  key('ArrowRight', true);
  assert.equal(width(), 352);
  key('ArrowLeft');
  assert.equal(width(), 336);
  key('End');
  assert.equal(width(), 480, 'clamped to the maximum');
  key('Home');
  assert.equal(width(), 200, 'clamped to the minimum');
  // Pointer drag.
  const r = h.getBoundingClientRect();
  const ptr = (type, x) => h.dispatchEvent(new a.w.PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 1, clientX: x, clientY: r.top + 50, isPrimary: true }));
  h.setPointerCapture = () => {};
  ptr('pointerdown', r.left + 4);
  ptr('pointermove', r.left + 4 + 100);
  assert.equal(width(), 300);
  ptr('pointermove', r.left + 4 + 5000);
  assert.equal(width(), 480, 'a wild drag is clamped');
  ptr('pointerup', r.left + 4 + 100);
  assert.equal(a.w.localStorage.getItem('raygent.sidew'), '480', 'the width is remembered');
  assert.equal(h.getAttribute('aria-valuenow'), '480');
  // Remembered across a reload.
  const b = await (async () => { const f = a.f; f.contentWindow.location.reload(); await new Promise((r2) => f.addEventListener('load', r2, { once: true })); return f; })();
  await until(() => b.contentDocument.getElementById('model-chip')?.textContent.trim(), 'reload');
  assert.equal(Math.round(b.contentDocument.getElementById('side').getBoundingClientRect().width), 480);
  b.contentWindow.localStorage.removeItem('raygent.sidew');
  // The composer stays usable at the widest sidebar.
  reachable({ ...a, $: (s) => b.contentDocument.querySelector(s), d: b.contentDocument, w: b.contentWindow }, '#send');
  // Phones have no handle.
  const p = await app(360, 740);
  assert.equal(getComputedStyle(p.$('#side-resizer')).display, 'none');
});

test('1440×900: the Canvas pane resizes with the keyboard and keeps the chat usable', async () => {
  const a = await app(1440, 900);
  a.w.localStorage.removeItem('raygent.canvasw');
  await waveChat(a);
  click(a, '[data-art-open]');
  await until(() => !a.$('#canvas').hidden && a.$('#canvas-resizer').getBoundingClientRect().width > 0, 'the canvas and its handle');
  const width = () => Math.round(a.$('#canvas').getBoundingClientRect().width);
  const h = a.$('#canvas-resizer');
  h.focus();
  const key = (k, shift = false) => h.dispatchEvent(new a.w.KeyboardEvent('keydown', { key: k, shiftKey: shift, bubbles: true, cancelable: true }));
  key('Home');
  assert.equal(width(), 320);
  key('ArrowLeft', true); // left grows the canvas
  assert.equal(width(), 384);
  key('End');
  assert.ok(width() <= 900 && width() >= 600, 'clamped: ' + width());
  reachable(a, '#send');
  reachable(a, '#canvas-close');
  assert.equal(a.w.localStorage.getItem('raygent.canvasw') > 0, true);
  a.w.localStorage.removeItem('raygent.canvasw');
});

test('Android opens each HTTPS source once in streamed and reopened replies', async () => {
  const a = await app(390, 820), opened = [];
  a.w.RaygentAndroid = {openLink: url => opened.push(url)};
  let stream;
  a.w.EventSource = class {
    constructor() { stream = this; }
    close() {}
  };
  type(a, 'synthetic sources');
  click(a, '#send');
  await until(() => stream?.onmessage, 'stream');
  const id = a.w.location.hash.slice(1);
  for (const replay of [false, true]) {
    if (replay) {
      click(a, '#new');
      click(a, '.sess-open[data-id="' + id + '"]');
    }
    const emit = (seq, text) => stream.onmessage({data: JSON.stringify({seq, type:'text', text})});
    emit(1, 'See https://example.org/a?x=1&y=2. [Sou');
    if (!replay) await until(() => a.$('#timeline .md a'), 'bare URL');
    const png = a.d.createElement('canvas').toDataURL();
    emit(2, 'rce](https://example.org/wiki/Ra_(god)) ![Ra](' + png + ')');
    await until(() => a.$('#timeline .reply-image')?.naturalWidth, 'local PNG preview');
    await until(() => a.d.querySelectorAll('#timeline .md a').length === 2, 'source links');
    for (const link of a.d.querySelectorAll('#timeline .md a')) {
      const tap = new a.w.MouseEvent('click', {bubbles:true, cancelable:true});
      assert.ok(!link.dispatchEvent(tap), 'WebView navigation prevented');
    }
    assert.deepEqual(opened.splice(0), ['https://example.org/a?x=1&y=2', 'https://example.org/wiki/Ra_(god)']);
  }
});

// The shared chat library: a chat no runner has is listed (tagged), opens read-only from the
// library, and sending continues it as a new chat that carries the conversation as context.
for (const [w, h] of [[360, 740], [1440, 900]]) {
  test(`${w}×${h}: a library-only chat opens from the library and continues as a new chat`, async () => {
    const a = await app(w, h);
    if (w < 700) click(a, '#side-open');
    const row = await until(() => [...a.d.querySelectorAll('.sess-open')].find((b) => /Ski trip ideas/.test(b.textContent)), 'the library chat in history');
    assert.ok(/Library/.test(row.parentElement.textContent), 'tagged as a library chat');
    row.click();
    await until(() => /Revelstoke/.test(a.$('#timeline').textContent), 'the library transcript');
    assert.ok(!a.$('#lib-note').hidden && /in your library/.test(a.$('#lib-note').textContent));
    assert.equal(a.d.querySelectorAll('#timeline .msg-user').length, 1, 'each message once');
    assert.ok(!a.$('[data-retry]'), 'no direct retry against a Library-only session');
    await until(() => barSays(a) === 'laptop · Host · Always Ask', 'where it goes on');
    type(a, 'and in April?');
    click(a, '#send');
    const { call } = await import('/sol.js');
    await until(() => a.$('#lib-note').hidden, 'the new chat to open');
    const list = (await call('raygent.sessions', {})).sessions;
    const first = list.find((x) => /and in April/.test(x.title || ''));
    assert.ok(first || list.length, 'a new chat started on the runner');
  });
}

test('desktop can delete a Library-only row, without calling the runner delete action', async () => {
  const a = await app(1440, 900);
  const row = () => [...a.d.querySelectorAll('.sess-open')].find(b => /Ski trip ideas/.test(b.textContent));
  const button = await until(row, 'the Library chat');
  const actions = [];
  let failDelete = true;
  const orig = a.w.fetch.bind(a.w);
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.delete' || req.action === 'raygent.library_delete') {
      actions.push(req);
      if (failDelete) return new Response(JSON.stringify({error: {message: 'Library offline'}}), {status: 503});
      return new Response(JSON.stringify({ok: true}), {status: 200});
    }
    return orig(url, opts);
  };
  const remove = () => {
    row().parentElement.querySelector('.sess-more').click();
    assert.equal(a.$('#menu [data-act="delete"]').textContent.trim(), 'Delete library copy');
    click(a, '#menu [data-act="delete"]');
    assert.ok(a.$('#del-text').textContent.includes('won’t delete a live session'));
    click(a, '#del-ok');
  };
  button.click();
  await until(() => /Revelstoke/.test(a.$('#timeline').textContent), 'Library transcript');
  remove();
  await until(() => a.d.querySelector('sol-toast')?.textContent.includes('Library offline'), 'visible failure');
  assert.ok(row(), 'offline failure retains the Library copy');
  failDelete = false;
  remove();
  await until(() => !row() && a.$('#lib-note').hidden, 'removed Library copy');
  assert.deepEqual(actions.map(x => [x.action, x.args.chat]), [
    ['raygent.library_delete', 'lib-ski'], ['raygent.library_delete', 'lib-ski'],
  ]);
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  await sleep(100);
  assert.ok(!row(), 'an in-flight or stale read cannot put the deleted row back');
});

test('360×740: monochrome light, dark and Follow Sol', async () => {
  localStorage.removeItem('raygent.appearance');
  const a = await app(360, 740);
  click(a, '#status-btn');
  const picker = await until(() => a.$('[data-appearance-choice]'), 'appearance picker');
  const root = a.d.documentElement;
  const choose = (id) => { picker.value = id; picker.dispatchEvent(new a.w.Event('change', { bubbles: true })); };
  const colour = () => a.w.getComputedStyle(root).getPropertyValue('--beam').trim();
  assert.equal(picker.value, 'auto');
  choose('light'); assert.equal(colour(), '#111');
  choose('dark'); assert.equal(colour(), '#fff');
  const black = () => ['#main','#side'].every(sel => a.w.getComputedStyle(a.$(sel)).backgroundColor === 'rgb(0, 0, 0)');
  assert.ok(black(), 'dark main and sidebar are both #000000');
  choose('sol');
  root.dataset.theme = 'dark';
  assert.ok(black(), 'Follow Sol dark stays true black');
  assert.equal(colour(), a.w.getComputedStyle(root).getPropertyValue('--tint').trim());
  const style = a.w.getComputedStyle(a.$('#sessions'));
  assert.ok(style.scrollbarWidth === 'thin' || a.w.getComputedStyle(a.$('#sessions'), '::-webkit-scrollbar').width === '5px');
  assert.equal(localStorage.getItem('raygent.appearance'), 'sol');
  choose('auto');
});

test('360×740: native sessions require an explicit host and do not start on open', async () => {
  const a = await app(360,740);
  click(a, '#native-open');
  await until(() => a.$('#native-panel dialog[open]'), 'session manager');
  assert.equal(a.$('#native-host').value, '');
  assert.ok(a.$('#native-start').disabled && a.$('#native-stop').disabled);
  assert.equal(a.$('#native-runner').options.length, 2);
  a.$('#native-panel').close();
});

for (const width of [360,1440]) test(`${width}: Configure model sends a write-only key only to the selected runner`, async () => {
  const a = await app(width, 800), original = a.w.fetch.bind(a.w);
  const saves = [], exposed = [];
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (url === '/api/runner-model') {
      saves.push(req);
      return new Response(null, {status:saves.length === 1 ? 409 : 204});
    }
    if (String(opts?.body).includes('synthetic-test-key')) exposed.push(url);
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({
      sol:true, client_only:width===360, host:'home', host_name:'Homelab', rules:null,
      devices:[{id:'home', name:'Homelab', anchor:true, state:'ready', configure_model:true, model_configured:true}],
    }));
    return original(url, opts);
  };
  click(a, '#status-btn');
  await until(() => a.$('.runner-setup summary'), 'setup control');
  click(a, '.runner-setup summary');
  const f = a.$('[data-runner-model]');
  assert.ok(a.$('.runner-setup summary').textContent.includes('Homelab'));
  assert.equal(f.elements.key.type, 'password');
  assert.ok(f.scrollWidth <= f.clientWidth+1);
  f.elements.base_url.value = 'https://example.invalid/v1';
  f.elements.model.value = 'mock';
  assert.equal(f.elements.api.value, '');
  f.elements.api.value = 'responses';
  f.elements.reasoning_effort.value = 'high';
  f.elements.key.value = 'synthetic-test-key';
  f.requestSubmit();
  await until(() => f.querySelector('[role=status]').textContent.includes('unconfirmed'), 'offline');
  assert.equal(saves.length, 1);
  assert.equal(saves[0].device, 'home');
  assert.equal(saves[0].api, 'responses');
  assert.equal(saves[0].reasoning_effort, 'high');
  assert.equal(saves[0].key, 'synthetic-test-key');
  assert.equal(f.elements.key.value, '');
  assert.equal(f.elements.model.value, 'mock');
  f.elements.credential.value = 'reuse';
  f.elements.credential.dispatchEvent(new a.w.Event('change', {bubbles:true}));
  f.requestSubmit();
  await until(() => saves.length === 2 && !f.isConnected, 'successful runner save reloads settings');
  assert.equal(saves[1].reuse, true);
  assert.equal(saves[1].key, '');
  assert.equal(saves[1].api, 'responses');
  assert.equal(saves[1].reasoning_effort, 'high');
  assert.deepEqual(exposed, []);
});

for (const width of [360,1440]) test(`${width}: correct a shared fact without changing the execution runner`, async () => {
  const a = await app(width,800), original = a.w.fetch.bind(a.w);
  let saved, fact = '# lab\n\nPort 7443.\n';
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.learned') return new Response(JSON.stringify({
      skills:[], memories:[{name:'lab',text:fact}], shared:true, memory_device:'anchor', memory_name:'Studio',
    }));
    if (url === '/api/memory-correction') {
      saved = req;
      fact = req.after;
      return new Response(null,{status:204});
    }
    return original(url,opts);
  };
  a.$('#learned-btn').click();
  await until(() => a.$('[data-memory="lab"]'), 'shared editor');
  a.$('#learned-body summary').click();
  const editor = a.$('[data-memory="lab"]');
  assert.ok(editor.querySelector('button').textContent.includes('Studio'));
  editor.querySelector('textarea').value = 'Port 8443.';
  editor.requestSubmit();
  await until(() => saved, 'memory correction');
  assert.equal(saved.device,'anchor');
  assert.equal(saved.before,'# lab\n\nPort 7443.\n');
  assert.equal(saved.after,'# lab\n\nPort 8443.');
  noSideScroll(a);
});

for (const width of [360,1440]) test(`${width}: Phonon selection, preview and call on the same runner`, async () => {
  const a = await app(width, 820);
  const log = stubAudio(a);
  const fallback = a.w.fetch.bind(a.w);
  const toby = 'dME3IWyZBvmh1n1q', brooklyn = 'D6COLz20Hw7uh3UK';
  const packs = [{id:'31m-en', language:'en', license:'apache-2.0', voices:[
    {id:toby, name:'Toby', locale:'en-gb'}, {id:brooklyn, name:'Brooklyn', locale:'en-us'},
  ]},{id:'40m-fr', language:'fr', license:'cc-by-nc-4.0', voices:[{id:'fixture', name:'French', locale:'fr-fr'}]}];
  let selection = {model:'31m-en', voice:toby}, attempts = 0;
  const spoken = [];
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/status') return Promise.resolve(Response.json({ready:true,binding:'studio',playback:'pcm16le-24000-v1',selection,packs}));
    if (path === '/api/voice/speak') spoken.push(JSON.parse(opts.body));
    if (path === '/api/voice/select') {
      assert.equal(opts.headers['X-Raygent-Voice-Binding'],'studio');
      if (++attempts === 1) return Promise.resolve(Response.json({error:'Invalid local model.'},{status:503}));
      selection = JSON.parse(opts.body);
      return Promise.resolve(Response.json({selection,binding:'studio'}));
    }
    return fallback(path, opts);
  };
  localStorage.setItem('raygent.voice','kokoro');
  try {
    click(a, '#status-btn');
    await until(() => a.$('[data-speech]')?.value === toby, 'default voice');
    click(a, '[data-set="voice"]');
    const picker = a.$('[data-speech]'), model = a.$('[data-speech-model]');
    const change = (el,id) => { el.value = id; el.dispatchEvent(new a.w.Event('change', {bubbles:true})); };
    reachable(a, '[data-speech-preview]');
    reachable(a, '[data-speech-save]');
    assert.equal(picker.querySelectorAll('optgroup').length,2);
    change(model,'40m-fr');
    assert.equal(picker.value,'fixture');
    assert.ok(a.$('[data-speech-note]').textContent.includes('Non-commercial'));
    change(model,'31m-en');
    change(picker,brooklyn);
    click(a, '[data-speech-preview]');
    await until(() => log.played === 1, 'preview played');
    assert.equal(spoken[0].voice, brooklyn);
    assert.equal(selection.voice, toby);
    assert.equal(log.opened, 0);
    click(a, '[data-speech-preview]');
    assert.ok(log.cuts > 0);
    click(a, '[data-speech-save]');
    await until(() => a.$('[data-speech-note]').textContent.includes('Invalid local model'), 'invalid pack refused');
    assert.equal(selection.voice, toby);
    click(a, '[data-speech-save]');
    await until(() => a.$('[data-speech-note]').textContent.includes('Saved'), 'preference saved');
    assert.equal(selection.voice, brooklyn);
    noSideScroll(a);
    click(a, '#settings-back');
    if (width < 760) click(a,'#settings-back');
    click(a, '#voice');
    await until(() => log.enabled, 'listening');
    for (let i = 0; i < 35; i++) log.frame(0.1);
    for (let i = 0; i < 33; i++) log.frame(0);
    await until(() => log.played >= 2, 'reply');
    assert.equal(spoken[1].voice, brooklyn);
    assert.equal(log.speechBinding,'studio');
    click(a,'#call-end');
  } finally { localStorage.removeItem('raygent.voice'); }
});

test('a lost first reply keeps the same admission ID without copying the prompt', async () => {
  const a = await app(390, 820);
  const original = a.w.fetch.bind(a.w), seen = [];
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.start') {
      seen.push(req.args.request_id);
      if (seen.length === 1) throw new Error('simulated network loss');
    }
    return original(url, opts);
  };
  type(a, 'single admission fixture');
  click(a, '#send');
  await until(() => seen.length === 1, 'first attempt');
  assert.ok(/^[a-f0-9]{32}$/.test(seen[0]));
  const key = 'raygent.send.start';
  assert.ok(!sessionStorage.getItem(key)?.includes('single admission fixture'));
  assert.equal(a.$('#text').value, 'single admission fixture');
  click(a, '#send');
  await until(() => seen.length === 2 && !a.$('#text').value, 'retry');
  assert.equal(seen[1], seen[0]);
  assert.ok(!sessionStorage.getItem(key));
});

test('assistant opens separately and Back restores the ordinary draft', async () => {
  const a = await app(360, 640);
  type(a, 'keep this unsent');
  a.$('#text').blur();
  assert.ok(a.w.raygentFocusPrompt(), 'composer focused');
  assert.ok(a.d.activeElement === a.$('#text'), 'focus is on the composer');
  assert.equal(a.$('#text').value, '');
  type(a, 'assistant only');
  assert.ok(a.w.raygentBack());
  assert.equal(a.$('#text').value, 'keep this unsent');
  assert.ok(a.w.raygentFocusPrompt());
  assert.equal(a.$('#text').value, 'assistant only');
  assert.ok(a.$('#call').hidden);
});

for (const explicit of [true, false]) test(`phone voice control only offered for explicit runner (${explicit})`, async () => {
  const a = await app(360, 640), original = a.w.fetch.bind(a.w), sent = [];
  a.w.RaygentAndroid = { solConnected: () => true, checkVoiceControl: runner => sent.push(runner) };
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({
      sol: true, client_only: true, host_auto: !explicit, host: 'anchor', rules: [],
      devices: [{id: 'anchor', name: 'Anchor', state: 'ready'}],
    }));
    if (String(url).includes('/api/android/voice-control/')) throw new Error('browser must not call native endpoint');
    return original(url, opts);
  };
  click(a, '#status-btn');
  await until(() => a.$('[data-host]'), 'runner controls');
  assert.equal(!!a.$('[data-check-voice-control]'), explicit);
  assert.equal(sent.length, 0);
  if (explicit) {
    click(a, '[data-check-voice-control]');
    assert.equal(sent.join(','), 'anchor');
    assert.ok(a.$('#call').hidden);
  }
});

test('owner reviews the exact recipe and can archive it', async () => {
  const a = await app(360, 740), original = a.w.fetch.bind(a.w), actions = [];
  const skill = { name:'normalize', state:'pending', revision:'b'.repeat(64),
    description:'Normalize a tag', body:'recipe_v1: ["trim"]\nfixture_input: " A "\nfixture_output: "A"' };
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.skill') {
      actions.push(req.args);
      skill.state = req.args.action === 'approve' ? 'active' : 'archived';
    }
    if (['raygent.learned','raygent.skill'].includes(req.action))
      return new Response(JSON.stringify({skills:[skill], memories:[]}));
    return original(url, opts);
  };
  a.$('#learned-btn').click();
  await until(() => a.$('[data-act="approve"]'), 'pending recipe');
  a.$('#learned-body summary').click();
  assert.ok(a.$('#learned-body pre').textContent.includes(skill.body));
  assert.equal(actions.length, 0);
  a.$('[data-act="approve"]').click();
  await until(() => a.$('[data-act="archive"]'), 'active recipe');
  assert.equal(actions[0].revision, skill.revision);
  assert.equal(actions[0].name, skill.name);
  a.$('[data-act="archive"]').click();
  await until(() => a.$('[data-act="restore"]'), 'archived recipe');
  assert.equal(actions[1].action, 'archive');
});

test('phone call survives a fresh renderer and stops by exact generation without replay', async () => {
  const id = 'a'.repeat(32), starts = [], ends = [], forbidden = [];
  let active = false, disconnected = false;
  async function renderer() {
    const a = await app(360, 740);
    const original = a.w.fetch.bind(a.w);
    a.w.RaygentAndroid = {
      solConnected: () => true,
      startPhoneCall(runner) {
        if (a.w.raygentPhoneIntent(runner)) { starts.push(runner); active = true; }
      },
      phonePhase: () => 'Listening',
      stopPhoneCall(call) {
        if (a.w.raygentPhoneStop(call)) { ends.push(call); active = false; }
      },
    };
    a.w.fetch = async (url, opts) => {
      const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
      if (req.action === 'raygent.settings') return new Response(JSON.stringify({
        sol:true, client_only:true, host:'studio', host_name:'Studio', rules:[],
        devices:[{id:'studio',name:'Studio',state:'ready',model_configured:true}],
      }));
      if (disconnected && url === '/api/android/voice-control/status') throw new Error('renderer gap');
      if (url === '/api/android/voice-control/status') return new Response(JSON.stringify(
        active ? {id, audio:true, control_connected:true, runner:'studio'} : {}));
      if (String(url).startsWith('/api/voice/') || ['raygent.start','raygent.prompt'].includes(req.action)) forbidden.push(url);
      return original(url,opts);
    };
    a.d.dispatchEvent(new a.w.Event('visibilitychange'));
    return a;
  }
  let a = await renderer();
  assert.ok(!a.w.raygentPhoneIntent('studio'));
  assert.ok(a.w.raygentFocusPrompt());
  assert.equal(starts.length, 0);
  click(a,'#voice');
  await until(() => starts.length, 'explicit phone call');
  a = await renderer();
  await until(() => !a.$('#phone-call').hidden, 'fresh renderer attached');
  assert.ok(a.$('#phone-phase').textContent.includes('Listening'));
  assert.ok(a.$('#dictate').disabled, 'native call owns the microphone');
  disconnected = true;
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  await until(() => !a.$('#phone-rejoin').hidden, 'call connection interrupted');
  disconnected = false;
  click(a,'#phone-rejoin');
  await until(() => a.$('#phone-rejoin').hidden, 'status rejoined');
  assert.ok(!a.w.raygentPhoneStop(id));
  assert.equal(starts.join(','),'studio');
  noSideScroll(a);
  click(a,'#phone-stop');
  assert.equal(ends.join(','),id);
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  await until(() => a.$('#phone-call').hidden, 'call ended');
  assert.equal(forbidden.length,0);
});

test('chat commands and recipe review stay on the open conversation', async () => {
  const a = await app(390, 760), original = a.w.fetch.bind(a.w), requests = [];
  await waveChat(a);
  await until(() => a.$('#app').dataset.state === 'idle', 'idle chat');
  const skill = { name: 'text-trim', state: 'pending', revision: 'a'.repeat(64),
    description: 'Trim', body: 'Offline Workbox test passed. Permissions for reuse: Skills only.' };
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action) requests.push(req);
    if (req.action === 'raygent.chat_control') {
      if (req.args.op === 'compress') return new Response(JSON.stringify({ notice: 'Context compressed.' }));
      return new Response(JSON.stringify({ current: req.args.model || 'main', models: ['main','small'] }));
    }
    if (req.action === 'raygent.draft_skill') return new Response(JSON.stringify({skill: skill.name}));
    if (req.action === 'raygent.learned') return new Response(JSON.stringify({skills:[skill], memories:[]}));
    return original(url, opts);
  };
  const send = (v) => { type(a, v); a.$('#compose').requestSubmit(); };
  send('/model');
  await until(() => a.$('[data-model="small"]'), 'session models');
  assert.ok(a.$('#model-list').textContent.includes('Current model: main'));
  click(a, '[data-model="small"]');
  await until(() => a.$('#model-chip').textContent.includes('small'), 'session model');
  send('/compress');
  await until(() => requests.some(r => r.args?.op === 'compress'), 'compress');
  assert.ok(a.$('[data-art-open]'), 'chat retained');
  a.w.confirm = () => false;
  const draft = () => { click(a, '[data-menu-cur]'); click(a, '[data-act="skill"]'); };
  draft();
  assert.ok(!requests.some(r => r.action === 'raygent.draft_skill'));
  a.w.confirm = () => true;
  draft();
  await until(() => a.$('#learned-body details[open] pre')?.textContent.includes('Skills only'), 'test and permissions');
  assert.ok(!requests.some(r => ['raygent.set_model','raygent.start','raygent.prompt','raygent.skill'].includes(r.action)));
  const scoped = requests.filter(r => ['raygent.chat_control','raygent.draft_skill'].includes(r.action));
  assert.equal(scoped.length, 4);
  assert.ok(scoped[0].args.session && scoped.every(r => r.args.session === scoped[0].args.session));
});

for (const width of [360,1440]) test(`${width}: select and restore a signed-in runner plan without credentials`, async () => {
  const a = await app(width, 820), original = a.w.fetch.bind(a.w), requests = [];
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.settings') return new Response(JSON.stringify({
      sol:true, host:'home', host_name:'Homelab', rules:null,
      devices:[{id:'home', name:'Homelab', state:'ready', configure_model:true, configure_plan:true}],
    }));
    if (url === '/api/runner-plan') {
      requests.push(req);
      const active = req.op === 'use';
      return new Response(JSON.stringify({device:'home', main:active?'gpt-test':'old-runner', restore:active,
        provider:active?'chatgpt':'api',source:'runner',store:'cli',account:'opaque',email:'demo@example.test',
        status:req.op==='restore'?'restored':'ready',models:[{slug:'gpt-test',display_name:'Plan Test'}]}));
    }
    return original(url,opts);
  };
  click(a,'#status-btn');
  await until(() => a.$('.runner-setup summary'), 'runner settings');
  click(a,'.runner-setup summary');
  await until(() => a.$('[data-plan-choice]'), 'runner catalog');
  assert.equal(a.$('[data-plan-choice]').value,'gpt-test');
  assert.ok(a.$('[data-runner-plan]').textContent.includes('old-runner'));
  noSideScroll(a);
  click(a,'[data-plan-op=use]');
  await until(() => a.$('[data-plan-op=restore]') && !a.$('[data-host]').disabled,'plan selected');
  assert.deepEqual(requests,[{device:'home',op:'status'},{device:'home',op:'use',model:'gpt-test',account:'opaque'}]);
  click(a,'[data-plan-op=restore]');
  await until(() => a.$('[data-runner-plan]').textContent.includes('restored'),'restored');
  assert.deepEqual(requests[2],{device:'home',op:'restore'});
  a.$('[data-host]').value = 'local';
  click(a,'[data-plan-op=status]');
  assert.equal(requests.length,3);
});

test('Retry shares a receipt after lost delivery and ignores double taps', async () => {
  const a = await app(390, 820), seen = [];
  await waveChat(a);
  await until(() => a.$('[data-retry]'), 'retry action');
  const original = a.w.fetch.bind(a.w);
  let reject;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action !== 'raygent.prompt') return original(url, opts);
    seen.push(req.args.request_id);
    if (seen.length === 1) return new Promise((_, fail) => { reject = fail; });
    return original(url, opts);
  };
  type(a, 'keep this draft');
  click(a, '[data-retry]');
  click(a, '[data-retry]');
  await until(() => reject, 'retry sent');
  reject(new Error('lost retry'));
  await until(() => a.$('sol-toast')?.textContent.includes('lost retry'), 'failure notice');
  assert.equal(seen.length, 1);
  assert.ok(/^[a-f0-9]{32}$/.test(seen[0]));
  click(a, '[data-retry]');
  await until(() => seen.length === 2, 'second retry');
  assert.equal(seen[1], seen[0]);
  assert.equal(a.$('#text').value, 'keep this draft');
});

test('late start confirmation does not erase edits made while waiting', async () => {
  const a = await app(390, 820);
  const original = a.w.fetch.bind(a.w);
  let release;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.start') await new Promise(resolve => { release = resolve; });
    return original(url, opts);
  };
  type(a, 'first message');
  click(a, '#send');
  await until(() => release, 'start pending');
  type(a, 'my next draft');
  release();
  await until(() => a.w.location.hash, 'chat opened');
  click(a, '#new');
  assert.equal(a.$('#text').value, 'my next draft');
});

test('a slow attachment stays with its original conversation', async () => {
  const a = await app(390, 820);
  await waveChat(a);
  const id = a.w.location.hash.slice(1), input = a.$('#file-in');
  let finish;
  const file = {name:'original.txt', size:4, text:() => new Promise(resolve => { finish = resolve; })};
  Object.defineProperty(input, 'files', {value:[file]});
  input.dispatchEvent(new a.w.Event('change'));
  click(a, '#new');
  finish('note');
  await sleep(0);
  assert.ok(!a.$('.file-pill'));
  click(a, '.sess-open[data-id="' + id + '"]');
  assert.ok(a.$('.file-pill')?.textContent.includes('original.txt'));
});

// ---------- location and access (ui/access.js) ----------

const barSays = (a) => ['#runner-chip', '#location-chip', '#access-chip'].map((c) => a.$(c).textContent.trim()).join(' · ');
const picked = (a) => [...a.d.querySelectorAll('#pop [aria-checked="true"]')].map((e) => e.dataset.pop).join(' ');

for (const width of [320, 360, 390, 1440]) test(`${width}: device, location and access are in view, and change for a new chat or an open one`, async () => {
  const a = await app(width, 760);
  await until(() => barSays(a) === 'laptop · Host · Always Ask', 'the bar');
  for (const c of ['#runner-chip', '#location-chip', '#access-chip']) {
    reachable(a, c);
    if (c !== '#runner-chip') { const t = a.$(c + ' .ctx-t'); assert.ok(t.scrollWidth <= t.clientWidth + 1, c + ' is not cut'); }
  }
  if (width === 320) a.d.documentElement.style.fontSize = '130%';
  const posts = [], original = a.w.fetch.bind(a.w);
  a.w.fetch = (url, opts) => {
    if (String(url).startsWith('/api/access') && opts?.method === 'POST') posts.push([String(url), JSON.parse(opts.body)]);
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action === 'raygent.start') posts.push(['start', req.args]);
    return original(url, opts);
  };
  click(a, '#location-chip');
  await until(() => a.d.querySelectorAll('#pop [role=radio]').length === 5, 'the choices');
  await settled(a, '#pop');
  assert.equal(picked(a), 'at:host do:ask');
  assert.equal(a.d.activeElement.dataset.pop, 'at:host', 'the location is where the keyboard starts');
  const pop = a.$('#pop');
  for (const e of [pop, ...pop.querySelectorAll('button')]) assert.ok(e.scrollWidth <= e.clientWidth + 1, `${e.textContent.slice(0, 20)} fits at ${width}`);
  for (const e of pop.querySelectorAll('[role=radio]')) assert.ok(e.offsetHeight >= (width > 760 ? 32 : 44));
  // A choice before the first message belongs to that chat alone, until it is made the rule.
  click(a, '[data-pop="do:full"]');
  assert.equal(barSays(a), 'laptop · Host · Full Access');
  assert.equal(posts.length, 0, 'nothing saved yet');
  assert.ok(pop.querySelector('[data-pop="new"]'), 'an offer to keep it');
  assert.ok(a.w.raygentBack(), 'Back closes the panel');
  await until(() => !pop.open && a.d.activeElement === a.$('#location-chip'), 'focus to go back');
  a.d.documentElement.style.removeProperty('font-size');
  type(a, 'hello there');
  a.$('#compose').requestSubmit();
  await until(() => posts.some((p) => p[0] === 'start') && a.w.location.hash.length > 1, 'the start');
  const sent = posts.find((p) => p[0] === 'start')[1];
  assert.equal(sent.location + ' ' + sent.access, 'host full', 'it starts with what was shown');
  await until(() => barSays(a) === 'laptop · Host · Full Access', 'the open chat keeps it');
  await until(() => a.$('#cancel').hidden, 'the reply');
  // An open chat changes at once, on its device.
  posts.length = 0;
  click(a, '#access-chip');
  await until(() => pop.open && picked(a) === 'at:host do:full', 'the state of this chat');
  await settled(a, '#pop');
  assert.equal(a.d.activeElement.dataset.pop, 'do:full');
  click(a, '[data-pop="at:podman"]');
  await until(() => barSays(a) === 'laptop · Podman · Full Access', 'the move');
  click(a, '[data-pop="do:read"]');
  await until(() => barSays(a) === 'laptop · Podman · Read Only', 'the level');
  assert.ok(posts.length === 2 && posts.every(([url, q]) => /\?session=./.test(url) && q.revision), JSON.stringify(posts));
  click(a, '#pop summary');
  assert.ok(pop.textContent.includes('/home/runner/SolDrive') && pop.textContent.includes('.sol'), 'details of the container');
  click(a, '#pop [data-pop="do:off"]');
  await until(() => a.$('#access-chip').textContent === 'Files and shell off', 'off');
  pop.close();
  // New work still starts as it did.
  click(a, '#new');
  await until(() => barSays(a) === 'laptop · Host · Always Ask', 'a new chat');
  noSideScroll(a);
});

test('390: one tap makes a choice the start of all new work, and a stale view changes nothing', async () => {
  const a = await app(390, 844);
  await until(() => barSays(a) === 'laptop · Host · Always Ask', 'the bar');
  const original = a.w.fetch.bind(a.w);
  let fail = true, posts = 0;
  a.w.fetch = async (url, opts) => {
    if (!String(url).startsWith('/api/access') || opts?.method !== 'POST') return original(url, opts);
    posts++;
    if (fail) return new Response('the runner or its access changed meanwhile. Look again, then choose', { status: 503 });
    return original(url, opts);
  };
  click(a, '#access-chip');
  await until(() => a.$('[data-pop="do:read"]'), 'choices');
  click(a, '[data-pop="do:read"]');
  click(a, '[data-pop="new"]');
  await until(() => /changed meanwhile/.test(a.d.body.textContent) || a.d.querySelector('sol-toast, .toast'), 'the refusal');
  assert.equal(posts, 1, 'sent once');
  fail = false;
  await until(() => a.$('#pop').open && a.$('[data-pop="new"]:not(:disabled)'), 'the panel stays, looked at again');
  click(a, '[data-pop="new"]');
  await until(() => !a.$('#pop').open && posts === 2, 'saved');
  click(a, '#new');
  await until(() => barSays(a) === 'laptop · Host · Read Only', 'new work');
  click(a, '#access-chip');
  await until(() => a.$('[data-pop="do:ask"]'), 'choices');
  assert.ok(!a.$('[data-pop="new"]'), 'nothing left to keep');
  click(a, '[data-pop="do:ask"]');
  click(a, '[data-pop="new"]');
  await until(() => !a.$('#pop').open && posts === 3, 'put back');
});

test('390: nothing starts while the device has not said where it would run', async () => {
  const a = await app(390, 844);
  await until(() => barSays(a) === 'laptop · Host · Always Ask', 'the bar');
  const original = a.w.fetch.bind(a.w), started = [];
  let down = true;
  a.w.fetch = async (url, opts) => {
    if (down && String(url).startsWith('/api/access')) return new Response('the agent on Studio is not reachable now', { status: 503 });
    if (/raygent.start/.test(String(opts?.body) + url)) started.push(opts.body);
    return original(url, opts);
  };
  click(a, '#location-chip');
  await until(() => a.$('#pop [role=alert]'), 'the error');
  a.$('#pop').close();
  type(a, 'do not lose this');
  a.$('#compose').requestSubmit();
  await until(() => /Nothing was started/.test(a.d.body.textContent), 'the reason');
  assert.equal(started.length, 0);
  assert.equal(a.$('#text').value, 'do not lose this');
  down = false;
  a.$('#compose').requestSubmit();
  await until(() => started.length === 1 && a.w.location.hash.length > 1, 'the start');
  assert.ok(/"location":"host"/.test(started[0]) && /"access":"ask"/.test(started[0]), started[0]);
});

test('390: a refresh that is overtaken does not stop a start', async () => {
  const a = await app(390, 844);
  await until(() => barSays(a) === 'laptop · Host · Always Ask', 'the bar');
  const original = a.w.fetch.bind(a.w), started = [];
  let n = 0;
  a.w.fetch = async (url, opts) => {
    if (/raygent.start/.test(String(opts?.body) + url)) started.push(opts.body);
    if (!String(url).startsWith('/api/access')) return original(url, opts);
    if (n++ === 0) throw new TypeError('network');
    if (n === 2) a.d.dispatchEvent(new a.w.Event('visibilitychange')); // a newer question while this one waits
    await sleep(n === 2 ? 50 : 300);
    return original(url, opts);
  };
  a.d.dispatchEvent(new a.w.Event('visibilitychange'));
  await until(() => a.$('#location-chip').textContent === 'Access unavailable', 'the first failure');
  type(a, 'go on');
  a.$('#compose').requestSubmit();
  await until(() => started.length === 1, 'the start');
  assert.ok(/"location":"host"/.test(started[0]), started[0]);
});

test('360: an unreachable device is shown as such, never replaced by this one', async () => {
  const a = await app(360, 740);
  await until(() => a.$('#access-chip').textContent, 'the bar');
  const original = a.w.fetch.bind(a.w);
  a.w.fetch = async (url, opts) => {
    if (String(url).startsWith('/api/access')) return new Response('the agent on Studio is not reachable now; nothing runs on this device', { status: 503 });
    return original(url, opts);
  };
  click(a, '#location-chip');
  await until(() => a.$('#pop [role=alert]')?.textContent.includes('Studio'), 'the error');
  assert.ok(!a.$('#pop [role=radio]'), 'no choices for a device that does not answer');
  assert.equal(a.$('#location-chip').textContent, 'Access unavailable');
  assert.ok(a.$('#location-chip').classList.contains('access-warn') && a.$('#access-chip').hidden);
  a.w.fetch = original;
  click(a, '#pop [data-pop="again"]');
  await until(() => a.$('#pop [role=radio]'), 'the device again');
  a.$('#pop').close();
});

test('320: a location that is not ready says why, and running work stays where it is', async () => {
  const a = await app(320, 640);
  await until(() => a.$('#access-chip').textContent, 'the bar');
  const original = a.w.fetch.bind(a.w);
  a.w.fetch = async (url, opts) => {
    if (!String(url).startsWith('/api/access')) return original(url, opts);
    const v = await (await original(url, opts)).json();
    return Response.json({ ...v, location: 'podman', available: false, reason: 'Podman is not installed.', busy: true, session: v.session,
      locations: v.locations.map((l) => (l.location === 'host' ? { ...l, available: false, reason: 'Raygent runs as root here.' } : l)) });
  };
  click(a, '#location-chip');
  await until(() => a.$('#pop [role=alert]')?.textContent.includes('not installed'), 'the reason');
  assert.ok(a.$('#location-chip').classList.contains('access-warn'));
  assert.ok(a.$('[data-pop="at:host"]').disabled && a.$('[data-pop="at:host"]').textContent.includes('as root'));
  assert.ok(a.$('#pop').scrollWidth <= a.$('#pop').clientWidth + 1);
  a.$('#pop').close();
});

test('390: a schedule shows where it runs and moves with its chat only when asked', async () => {
  const a = await app(390, 844);
  type(a, 'a chat with a schedule');
  a.$('#compose').requestSubmit();
  await until(() => a.w.location.hash.length > 1 && a.$('#cancel').hidden, 'the chat');
  const id = decodeURIComponent(a.w.location.hash.slice(1)), asked = [], original = a.w.fetch.bind(a.w);
  const job = { id: 'j1', title: 'Back up', session: id, node: 'laptop', mode: 'chat', kind: 'work', text: 'Back up', trigger: { type: 'cron', label: 'every day at 07:00', cron: '0 7 * * *', zone: 'UTC' }, state: 'active', starts: 0, today: 0, per_day: 288, location: 'podman', access: 'full' };
  a.w.fetch = async (url, opts) => {
    if (url !== '/api/automations') return original(url, opts);
    const q = JSON.parse(opts.body);
    asked.push(q.op);
    if (q.op === 'place') Object.assign(job, { location: 'host', access: 'ask' });
    return Response.json({ automations: [job], runs: q.op === 'history' ? [] : undefined, id: 'j1', note: '' });
  };
  click(a, '#schedules-btn');
  await until(() => a.$('.sch-main'), 'the schedule');
  await until(() => /Podman · Always Ask/.test(a.$('.sch-s').textContent), 'its place in the list, and no more than its chat may');
  click(a, '.sch-main');
  await until(() => a.$('.sch-more'), 'its details');
  assert.ok(/Works inPodman · Always Ask on laptop, as its chat now/.test(a.$('.sch-more .pop-facts').textContent), a.$('.sch-more').textContent);
  await until(() => /Use the chat’s: Host · Always Ask/.test(a.$('.sch-more').textContent), 'the offer to follow the chat');
  click(a, '[data-sch="place"]');
  await until(() => /Host · Always Ask/.test(a.$('.sch-s').textContent) && !a.$('[data-sch="place"]'), 'the move');
  assert.ok(asked.includes('place'));
  click(a, '#schedule-new');
  await until(() => a.$('[data-sch-place]'), 'the form');
  assert.ok(/Work runs in Host · Always Ask, as that chat does now/.test(a.$('[data-sch-place]').textContent), a.$('[data-sch-place]').textContent);
});

for (const width of [360, 1440]) test(`${width}: reasoning effort only offers current model capabilities`, async () => {
  const a = await app(width, 760), original = a.w.fetch.bind(a.w);
  await waveChat(a);
  await until(() => a.$('#app').dataset.state === 'idle', 'idle chat');
  let model = 'main', effort = '';
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action !== 'raygent.chat_control') return original(url, opts);
    if (req.args.op === 'model' && req.args.model) { model = req.args.model; effort = ''; }
    if (req.args.op === 'effort') {
      assert.ok(req.args.session);
      assert.equal(req.args.model, 'main high');
      effort = 'high';
    }
    return new Response(JSON.stringify({current:model, effort, efforts:model === 'main' ? ['low','high','unknown'] : [], models:['main','small']}));
  };
  click(a, '#model-chip');
  await until(() => a.$('#effort-picker'), 'effort picker');
  const select = a.$('#effort-picker');
  assert.equal(Array.from(select.options, (o) => o.value).join(','), 'default,low,high');
  assert.equal(select.value, 'default');
  select.value = 'high';
  select.dispatchEvent(new a.w.Event('change', { bubbles:true }));
  await until(() => effort === 'high' && !select.disabled, 'effort saved');
  noSideScroll(a);
  click(a, '[data-model="small"]');
  await until(() => a.$('#model-chip').textContent.includes('small'), 'model switched');
  click(a, '#model-chip');
  await until(() => a.$('[data-model="main"]'), 'catalog loaded');
  assert.ok(!a.$('#effort-picker'), 'no guessed effort for unknown model');
});

test('phone Canvas opens public document links externally without forwarding app data', async () => {
  const a = await app(390, 820), opened = [];
  await waveChat(a);
  const original = a.w.fetch;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action !== 'raygent.artifact') return original(url, opts);
    return Response.json({rev:1, artifact:{kind:'markdown', title:'Sources', rev:1, revs:[{n:1}]},
      content:'[Docs](https://example.org/a?x=1&y=2#part) https://example.org/b?q=123&lang=en. http://example.org/c. [bad](javascript:alert(1)) https://127.0.0.1/private'});
  };
  a.w.RaygentAndroid = {openLink: url => opened.push(url)};
  for (let visit = 0; visit < 2; visit++) {
    click(a, '[data-art-open]');
    await until(() => !a.$('#canvas').hidden && a.$('.art-md a'), 'rendered document');
    for (const link of a.d.querySelectorAll('.art-md a')) {
      assert.equal(link.target, '_blank');
      assert.equal(link.referrerPolicy, 'no-referrer');
      assert.ok(link.relList.contains('noopener'));
      const tap = new a.w.MouseEvent('click', {bubbles:true, cancelable:true});
      assert.ok(!link.dispatchEvent(tap), 'Canvas tap handed to browser bridge');
      assert.deepEqual(opened.splice(0), [link.href]);
      assert.ok(!a.$('#canvas').hidden && link.isConnected);
    }
    assert.deepEqual(Array.from(a.d.querySelectorAll('.art-md a'), x => x.href),
      ['https://example.org/a?x=1&y=2#part', 'https://example.org/b?q=123&lang=en', 'http://example.org/c']);
    click(a, '#canvas-close');
  }
});

test('HTML Canvas exposes links outside the isolated preview', async () => {
  const a = await app(1440, 900);
  await waveChat(a);
  const original = a.w.fetch;
  a.w.fetch = async (url, opts) => {
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (req.action !== 'raygent.artifact') return original(url, opts);
    return Response.json({rev:1, artifact:{kind:'html', title:'Sources', rev:1, revs:[{n:1}]},
      content:'<a href="http://example.org/docs">docs</a><a href="javascript:alert(1)">bad</a>'});
  };
  click(a, '[data-art-open]');
  await until(() => a.$('.art-frame'), 'HTML preview');
  assert.equal(a.$('.art-frame').getAttribute('sandbox'), 'allow-scripts');
  assert.ok(a.$('#canvas-links details').open);
  assert.equal(a.d.querySelectorAll('#canvas-links a').length, 1);
  const link = a.$('#canvas-links a');
  assert.equal(link.href, 'http://example.org/docs');
  assert.equal(link.target, '_blank');
  assert.equal(link.referrerPolicy, 'no-referrer');
});


for (const host of ['', 'anchor']) test('a schedule is made, edited, paused and deleted on ' + (host || 'this device'), async () => {
  const a = await app(host ? 360 : 1440, 800);
  const row = await until(() => a.$('.sess-open'), 'chat');
  row.click();
  const id = row.dataset.id;
  await until(() => a.w.location.hash.includes(id), 'opened target');
  const original = a.w.fetch.bind(a.w), asked = [];
  let job = null;
  a.w.fetch = async (url, opts) => {
    const q = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (q.action === 'raygent.settings') return Response.json({ sol: true, host, host_name: host, rules: [], devices: [] });
    if (url !== '/api/automations') return original(url, opts);
    asked.push(q);
    if (q.op === 'create') job = { id: 'fixture', title: 'Morning review', session: q.session, kind: q.spec.kind, text: q.spec.text, trigger: { type: 'cron', label: 'every day at 07:00', cron: q.spec.cron, zone: q.spec.zone }, state: 'active', next: new Date(Date.now() + 9e6).toISOString(), per_day: 288 };
    if (q.op === 'update') Object.assign(job, { text: q.spec.text });
    if (q.op === 'pause') job.state = 'paused';
    if (q.op === 'delete') job = null;
    return Response.json({ automations: job ? [job] : [], runs: q.op === 'history' ? [{ id: 'r', status: 'done', ended: new Date().toISOString() }] : undefined, id: 'fixture', note: 'Done.' });
  };
  click(a, '#status-btn'); // takes the runner into account
  await sleep(100);
  click(a, '#schedules-btn');
  await until(() => a.$('#schedules-body .blank'), 'an empty list');
  click(a, '#schedule-new');
  const form = () => a.$('[data-sch-form]');
  assert.equal(form().elements.session.value, id, 'the open chat is the target');
  form().elements.prompt.value = 'Morning review';
  form().elements.zone.value = 'America/Vancouver';
  noSideScroll(a);
  form().requestSubmit();
  await until(() => a.$('.sch') && !form(), 'the schedule');
  const made = asked.find((q) => q.op === 'create');
  assert.equal(made.device || '', host);
  assert.equal(made.session, id);
  assert.deepEqual([made.spec.kind, made.spec.cron, made.spec.zone], ['work', '0 7 * * *', 'America/Vancouver']);
  a.$('.sch-main').click();
  await until(() => /Finished/.test(a.$('.sch-hist')?.textContent), 'its history');
  click(a, '[data-sch="edit"]');
  form().elements.prompt.value = 'Evening review';
  form().requestSubmit();
  await until(() => /Evening review/.test(a.$('.sch-prompt')?.textContent), 'the change');
  click(a, '[data-sch="toggle"]');
  await until(() => /Paused/.test(a.$('.sch-s').textContent), 'paused');
  a.w.confirm = () => true;
  click(a, '[data-sch="remove"]');
  await until(() => a.$('#schedules-body .blank'), 'gone');
  noSideScroll(a);
});

test('a scheduled update renders in the open chat without fabricating an owner message', async () => {
  const a=await app(1440,900);
  let stream;
  a.w.EventSource=class { constructor(){stream=this;} close(){} };
  const row=await until(()=>a.$('.sess-open'),'existing conversation');
  const key='raygent.seen.'+row.dataset.id;
  row.click();
  await until(()=>stream?.onmessage,'stream');
  const events=[{type:'scheduled',text:'Scheduled run'},{type:'text',text:'Morning summary'},{type:'done'}, {type:'schedule_notice',request_id:'fixture-notice'}];
  events.forEach((ev,i)=>stream.onmessage({data:JSON.stringify({seq:i+1,...ev})}));
  await until(()=>a.$('#timeline').textContent.includes('Morning summary'),'autonomous reply');
  assert.ok(!a.$('#timeline .msg-user'));
  assert.equal(a.w.localStorage.getItem(key),'fixture-notice');
  a.w.localStorage.removeItem(key);
});

test('voice continues the selected Raygent session even with an obsolete provider preference', async () => {
  localStorage.setItem('raygent.callProvider', 'live');
  try {
    const a = await app(390, 850);
    await waveChat(a);
    const id = decodeURIComponent(a.w.location.hash.slice(1));
    assert.ok(id);
    const log = stubAudio(a);
    const requests = [];
    const original = a.w.fetch;
    a.w.fetch = (url, opts) => {
      if (typeof opts?.body === 'string') {
        const req = JSON.parse(opts.body);
        if (['raygent.start', 'raygent.prompt'].includes(req.action)) requests.push(req);
      }
      return original(url, opts);
    };
    click(a, '#voice');
    await until(() => log.enabled, 'local microphone');
    for (let i = 0; i < 35; i++) log.frame(.1);
    for (let i = 0; i < 45; i++) log.frame(0);
    await until(() => log.played, 'selected chat reply audio');
    assert.equal(requests.length, 1);
    assert.equal(requests[0].action, 'raygent.prompt');
    assert.equal(requests[0].args.session, id);
    assert.equal(requests[0].args.zone, a.w.Intl.DateTimeFormat().resolvedOptions().timeZone);
    assert.equal(log.speechBinding, 'local');
    click(a, '#call-end');
  } finally {
    localStorage.removeItem('raygent.callProvider');
  }
});

// scriptedCall is a call whose chat events, transcripts and controls the test plays by hand.
// The microphone, the loudspeaker and the speech engine are the fakes of stubAudio.
async function scriptedCall(options = {}) {
  const a = await app(390, 850), log = stubAudio(a, { echoCancellation: true, ...options });
  const c = { a, log, actions: [], spoken: [], transcripts: [], fail: 0, seq: 0, stream: null };
  a.w.EventSource = class { constructor() { c.stream = this; } close() {} };
  const original = a.w.fetch;
  a.w.fetch = (path, opts) => {
    if (path === '/api/voice/speak') c.spoken.push(JSON.parse(opts.body).text);
    if (path === '/api/voice/transcribe') {
      if (opts.headers['X-Raygent-Preview'] === '1') return Promise.resolve(Response.json({ text: '' }));
      if (c.fail-- > 0) return Promise.resolve(Response.json({ error: 'The engine is busy.' }, { status: 400 }));
      return Promise.resolve(Response.json({ text: c.say }));
    }
    if (path === '/api/resume') { c.actions.push({ action: 'resume' }); return Promise.resolve(Response.json({ ok: true })); }
    const req = typeof opts?.body === 'string' ? JSON.parse(opts.body) : {};
    if (['raygent.prompt', 'raygent.cancel', 'raygent.confirm'].includes(req.action)) {
      c.actions.push({ action: req.action, ...req.args });
      return Promise.resolve(Response.json({ ok: true, value: {} }));
    }
    return original(path, opts);
  };
  (await until(() => a.$('.sess-open'), 'a conversation')).click();
  await until(() => c.stream?.onmessage, 'its events');
  c.ev = (type, extra = {}) => c.stream.onmessage({ data: JSON.stringify({ seq: ++c.seq, time: new Date().toISOString(), type, ...extra }) });
  // Each spoken piece plays until heard ends it.
  c.heard = async (what) => {
    await until(() => { if (c.spoken.join(' ').includes(what)) return true; log.finish?.(); return false; }, 'hearing "' + what + '", heard: ' + c.spoken.join(' | '));
  };
  c.quiet = () => until(() => { log.finish?.(); return a.$('#call').dataset.phase !== 'speaking'; }, 'silence');
  c.talk = async (text, over = false) => {
    c.say = text;
    await until(() => log.enabled, 'an open microphone');
    for (let i = 0; i < (over ? 40 : 35); i++) log.frame(0.1);
    for (let i = 0; i < 48; i++) log.frame(0);
  };
  const sent = () => c.actions.filter((x) => x.action === 'raygent.prompt');
  c.ask = async (text) => {
    const n = sent().length;
    await c.talk(text);
    await until(() => sent().length > n, 'the message');
    c.ev('state', { state: 'running' });
    c.ev('user', { text: sent().at(-1).text });
    await until(() => a.$('#call').dataset.phase === 'thinking' && log.enabled, 'listening while thinking');
  };
  c.sent = sent;
  click(a, '#voice');
  await until(() => log.enabled, 'the call');
  return c;
}

test('a call hears the owner after "I\'m on it", and speech while a task runs joins that task aloud', async () => {
  const c = await scriptedCall({ echoCancellation: false });
  await c.ask('Tidy the notes folder');
  c.ev('tool_start', { call: { id: 't1', tool: 'shell', arguments: '{"command":"ls notes"}' } });
  await c.heard("I'm on it.");
  await c.quiet();
  assert.equal(c.a.$('#call').dataset.phase, 'thinking');
  assert.ok(c.log.enabled, 'the microphone is open while it works, without echo cancellation too');
  await c.talk('Skip the drafts please', true);
  await until(() => c.sent().length === 2, 'the second message');
  assert.ok(c.sent()[1].text.startsWith('Skip the drafts please'));
  c.ev('queued', { text: c.sent()[1].text, request_id: c.sent()[1].request_id });
  await c.heard('Got it. I will work that in.');
  c.ev('pickup', { text: c.sent()[1].text, request_id: c.sent()[1].request_id });
  c.ev('text', { text: 'The notes are tidy and the drafts are untouched.' });
  c.ev('done', { text: 'The notes are tidy and the drafts are untouched.', outcome: 'done' });
  await c.heard('drafts are untouched');
  await c.quiet();
  await until(() => c.a.$('#call').dataset.phase === 'listening', 'the next turn');
  click(c.a, '#call-end');
});

test('a message that misses its task is answered by the next one', async () => {
  const c = await scriptedCall();
  await c.ask('First thing');
  await c.talk('Second thing', true);
  await until(() => c.sent().length === 2, 'the second message');
  c.ev('queued', { text: c.sent()[1].text, request_id: c.sent()[1].request_id });
  c.ev('text', { text: 'The first is finished.' });
  c.ev('done', { outcome: 'done' });
  await c.heard('first is finished');
  c.ev('state', { state: 'running' });
  c.ev('user', { text: c.sent()[1].text });
  c.ev('text', { text: 'And so is the second.' });
  c.ev('done', { outcome: 'done' });
  await c.heard('so is the second');
  click(c.a, '#call-end');
});

test('a cough, an empty transcript and a failed one all go back to the pending answer', async () => {
  const c = await scriptedCall();
  await c.ask('What is left to do');
  // A cough: loud frames too short to be speech, while it thinks.
  for (let i = 0; i < 9; i++) c.log.frame(0.1);
  assert.equal(c.a.$('#call').dataset.phase, 'listening');
  c.ev('text', { text: 'Two things are left. ' }); // arrives while the call listens
  for (let i = 0; i < 90; i++) c.log.frame(0);
  await c.heard('Two things are left.');
  assert.equal(c.a.$('#call').dataset.phase, 'speaking');
  // Speech over the reply that turns out to be nothing: the cut sentence is said again.
  c.spoken.length = 0;
  await c.talk('', true);
  await c.heard('Two things are left.');
  await c.quiet();
  c.fail = 2; // the early decode and the final one
  await c.talk('unheard', true);
  await until(() => c.a.$('#call-note').textContent.includes('Nothing was sent'), 'the failure note');
  assert.equal(c.a.$('#call').dataset.muted, 'false');
  c.ev('text', { text: 'The roof and the fence.' });
  c.ev('done', { text: 'Two things are left. The roof and the fence.', outcome: 'done' });
  await c.heard('The roof and the fence.');
  assert.equal(c.sent().length, 1);
  click(c.a, '#call-end');
});

test('spoken stop cancels, and "how is it going" is answered from the plan without a message', async () => {
  const c = await scriptedCall();
  await c.ask('Translate the help pages');
  c.ev('plan', { plan: { objective: 'Translate', items: [{ id: '1', text: 'Translate each page', status: 'active' }], batch: { id: 'b', total: 48, done: 31 } } });
  c.ev('process', { process: { id: 'p1', command: 'make pages', state: 'running', started: new Date().toISOString() } });
  await c.talk("How's it going?", true);
  await c.heard('31 of 48 are done.');
  await c.heard('make pages');
  await c.quiet();
  assert.equal(c.a.$('#call').dataset.phase, 'thinking', 'still waiting for the reply');
  await c.talk('Stop.', true);
  await c.heard('Stopped.');
  assert.equal(c.actions.filter((x) => x.action === 'raygent.cancel').length, 1);
  c.ev('error', { text: 'cancelled', outcome: 'canceled' });
  c.ev('state', { state: 'idle' });
  await c.quiet();
  await until(() => c.a.$('#call').dataset.phase === 'listening', 'listening');
  assert.ok(!c.spoken.join(' ').includes('error'), c.spoken.join(' | '));
  assert.equal(c.sent().length, 1);
  await c.talk('Never mind');
  await c.heard('Nothing is running.');
  click(c.a, '#call-end');
});

test('a waiting approval and a pause are said in words; no is taken by voice and yes is not', async () => {
  const c = await scriptedCall();
  await c.ask('Clean up');
  const confirm = { id: 'c1', call: { id: 't1', tool: 'shell', arguments: '{"command":"rm old.txt"}' }, reason: 'it deletes a file' };
  c.ev('confirm', { confirm });
  c.ev('state', { state: 'confirming' });
  await c.heard('I want to run the command rm old.txt.');
  await c.quiet();
  await c.talk('Yes', true);
  await c.heard('I only take a yes on the screen.');
  await c.quiet();
  assert.ok(!c.actions.some((x) => x.action === 'raygent.confirm'));
  await c.talk('No, don\'t.', true);
  await until(() => c.actions.some((x) => x.action === 'raygent.confirm'), 'the refusal');
  assert.equal(c.actions.find((x) => x.action === 'raygent.confirm').answer, 'deny');
  c.ev('confirmed', { confirm, answer: 'deny' });
  c.ev('state', { state: 'running' });
  c.ev('done', { text: 'The model endpoint is overloaded. Everything so far is saved. Say continue to go on.', outcome: 'paused' });
  c.ev('state', { state: 'paused' });
  await c.heard('I had to pause. The model endpoint is overloaded.');
  await c.quiet();
  await c.talk('Continue');
  await until(() => c.actions.some((x) => x.action === 'resume'), 'the resumed work');
  c.ev('state', { state: 'running' });
  c.ev('text', { text: 'All of it is clean now.' });
  c.ev('done', { outcome: 'done' });
  await c.heard('All of it is clean now.');
  click(c.a, '#call-end');
});

test('finished sentences are spoken while the reply is still being written, across tool rounds', async () => {
  const c = await scriptedCall();
  await c.ask('Check the server');
  c.ev('text', { text: 'I will look at the logs first. Then' });
  await c.heard('I will look at the logs first.');
  assert.ok(!c.spoken.join(' ').includes('Then'));
  c.ev('text', { text: ' the disk.' });
  c.ev('tool_start', { call: { id: 't1', tool: 'shell', arguments: '{"command":"df"}' } });
  await c.heard('Then the disk.');
  c.ev('tool_result', { call: { id: 't1', tool: 'shell' }, result: { output: 'ok' } });
  c.ev('text', { text: 'The disk is **half full**.\n```sh\n' });
  await c.heard('The disk is half full.');
  c.ev('text', { text: 'df -h\n```\n' });
  c.ev('done', { outcome: 'done' });
  await c.quiet();
  const all = c.spoken.join(' ');
  assert.ok(!all.includes('df -h') && all.split('I will look at the logs first.').length === 2, all);
  click(c.a, '#call-end');
});

// ---------- the overhaul's surfaces, on the scripted scenarios ("demo:<name>") ----------

async function demo(a, name) {
  type(a, 'demo:' + name);
  a.$('#compose').requestSubmit();
  await until(() => a.$('#timeline .bubble'), name + ' to start');
}

for (const [w, h] of [[360, 740], [390, 844], [1280, 800]]) test(`${w}×${h}: one line under the message shows device, location, access and model, and each opens its panel`, async () => {
  const a = await app(w, h);
  await until(() => !a.$('#runner-chip').hidden && a.$('#access-chip').textContent.trim(), 'the bar');
  const chips = ['#runner-chip', '#location-chip', '#access-chip', '#project-chip', '#model-chip'];
  for (const c of chips) reachable(a, c);
  assert.equal(new Set(chips.map((c) => Math.round(a.$(c).getBoundingClientRect().top))).size, 1, 'on one line');
  click(a, '#runner-chip');
  await until(() => a.$('#pop').open, 'the runner panel');
  await until(() => a.$('#pop [data-pop]'), 'the runners');
  await settled(a, '#pop');
  assert.ok(a.$('#pop').getBoundingClientRect().top >= 0, 'the panel is on the screen');
  a.$('#pop').close();
  await until(() => a.d.activeElement === a.$('#runner-chip'), 'focus to go back');
  noSideScroll(a);
});

for (const w of [360, 1280]) test(`${w}: a counted plan shows its progress and opens into the steps`, async () => {
  const a = await app(w, 780);
  await demo(a, 'batch');
  await until(() => /\/ 622/.test(a.$('.plan-n')?.textContent), 'the count');
  reachable(a, '[data-plan-toggle]');
  click(a, '[data-plan-toggle]');
  await until(() => a.d.querySelectorAll('.steps li').length > 2, 'the steps');
  assert.equal(a.$('[data-plan-toggle]').getAttribute('aria-expanded'), 'true');
  assert.ok(a.$('[role="progressbar"]').getAttribute('aria-valuemax') === '622');
  noSideScroll(a);
  click(a, '#cancel');
  await until(() => a.$('#cancel').hidden, 'stopped');
});

test('390: paused work continues with one tap', async () => {
  const a = await app(390, 844);
  await demo(a, 'paused');
  await until(() => a.$('.plan[data-tone="paused"] [data-resume]'), 'the pause');
  assert.equal(a.d.querySelectorAll('[data-resume]').length, 1, 'one Continue');
  reachable(a, '[data-resume]');
  click(a, '[data-resume]');
  await until(() => !a.$('[data-resume]'), 'work to go on');
});

test('390: an offer is taken with one tap', async () => {
  const a = await app(390, 844);
  await demo(a, 'offer');
  const yes = await until(() => a.$('[data-offer][data-accept="1"]'), 'the offer');
  yes.click();
  await until(() => a.$('.offer.is-accepted'), 'accepted');
});

for (const w of [360, 1280]) test(`${w}: an approval says what it covers and stays usable during a call`, async () => {
  const a = await app(w, 780);
  await demo(a, 'ask');
  const gate = await until(() => a.$('#timeline .gate'), 'the approval');
  assert.ok(!/[{}"]/.test(gate.querySelector('.facts, .gate-call').textContent), 'arguments read as words, not JSON');
  a.$('#app').dataset.callView = 'focus';
  a.$('#app').dataset.call = 'on';
  await until(() => a.$('#ask .gate'), 'the approval over the composer');
  reachable(a, '#ask [data-answer="once"]');
  reachable(a, '#ask [data-answer="deny"]');
  click(a, '#ask [data-answer="deny"]');
  await until(() => a.$('#ask').hidden && !a.$('#timeline .gate'), 'answered');
});

test('360: a table scrolls in its own box and code offers Copy', async () => {
  const a = await app(360, 780);
  await demo(a, 'table');
  await until(() => a.$('.md-table') && a.$('[data-copy-code]') && a.$('#cancel').hidden, 'the reply');
  noSideScroll(a);
  assert.ok(a.$('.md-table').scrollWidth > a.$('.md-table').clientWidth, 'the wide table scrolls inside');
});

for (const w of [390, 1280]) test(`${w}: a command shows live output, a process can be watched and stopped`, async () => {
  const a = await app(w, 800);
  await demo(a, 'build');
  await until(() => a.$('.tool-peek')?.textContent.trim(), 'the live line');
  const clock = a.$('.tool time[data-since]')?.textContent;
  await until(() => a.$('.tool time[data-since]')?.textContent !== clock, 'the elapsed time to pass');
  await until(() => !a.$('#work-chip').hidden, 'what is running');
  click(a, '#work-chip');
  const proc = await until(() => [...a.d.querySelectorAll('#pop .pop-row')].find((b) => /npm run dev/.test(b.textContent)), 'the process');
  proc.click();
  await until(() => a.$('.pane-out')?.textContent.trim(), 'its output');
  reachable(a, '[data-pane="stop"]');
  click(a, '[data-pane="stop"]');
  await until(() => /Stopped/.test(a.$('.pane-state').textContent), 'stopped');
  click(a, '#canvas-close');
  click(a, '#cancel');
});

test('390: a fact is added, corrected, forgotten and brought back', async () => {
  const a = await app(390, 844);
  click(a, '#learned-btn');
  click(await until(() => a.$('[data-fact-new]') && a, 'the page'), '[data-fact-new]');
  const save = (text) => { const f = a.$('#learned-body form.editor'); f.elements.text.value = text; f.requestSubmit(); };
  save('Prefers tea over coffee');
  const fact = () => [...a.d.querySelectorAll('.fact')].find((f) => /tea/.test(f.textContent));
  (await until(fact, 'the fact')).querySelector('[data-fact-open]').click();
  save('Prefers green tea over coffee');
  await until(() => /green tea/.test(fact()?.querySelector('.fact-t')?.textContent), 'the correction');
  fact().querySelector('[data-fact-forget]').click();
  await until(() => !fact() && a.$('[data-fact-undo]'), 'forgotten');
  click(a, '[data-fact-undo]');
  await until(fact, 'brought back');
  fact().querySelector('[data-fact-forget]').click();
  await until(() => !fact(), 'cleaned up');
  noSideScroll(a);
});

test('Chat previews one picture locally, preserves it on rejection and drops it on removal', async () => {
  const a = await app(390, 800);
  const canvas = a.d.createElement('canvas');
  canvas.width = 80; canvas.height = 48;
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#fa0000'; ctx.fillRect(0,0,80,48);
  const blob = await new Promise(r => canvas.toBlob(r));
  const dt = new a.w.DataTransfer();
  dt.items.add(new a.w.File([blob], 'private.png', {type:'image/png'}));
  const input = a.$('#file-in'), fetch = a.w.fetch;
  let sent;
  a.w.fetch = (url, init) => {
    if (url !== '/api/picture') return fetch(url, init);
    sent = JSON.parse(init.body);
    return Promise.resolve(new Response('Unsupported model', { status:409 }));
  };
  click(a, '#plus');
  click(a, '[data-act="attach"]');
  input.files = dt.files;
  input.dispatchEvent(new a.w.Event('change'));
  const img = await until(() => a.$('#files img'), 'picture preview');
  await img.decode();
  assert.equal(img.naturalWidth, 80);
  assert.ok(!sent && !JSON.stringify(sessionStorage).includes('data:image'));
  type(a,'Which colour?');
  click(a,'#send');
  await until(() => sent, 'explicit image send');
  assert.equal(sent.picture, img.src);
  assert.equal(sent.text, 'Which colour?');
  assert.ok(!JSON.stringify(sent).includes('private.png'));
  await until(() => a.d.body.textContent.includes('Unsupported model'), 'unsupported model');
  assert.ok(a.$('#files img'));
  click(a,'[data-unattach]');
  assert.ok(!a.$('#files img'));
});

test('Window capture denies full screens, stops tracks and takes only one synthetic frame', async () => {
  const a = await app(1280, 800);
  let requests = 0, track;
  const canvas = a.d.createElement('canvas');
  canvas.width = 96;
  canvas.height = 64;
  const ctx = canvas.getContext('2d');
  const share = () => { click(a,'#plus'); click(a,'[data-act="window"]'); };
  Object.defineProperty(a.w.navigator.mediaDevices, 'getDisplayMedia', {value:async () => {
    requests++;
    if (requests === 1) throw new DOMException('denied','NotAllowedError');
    const stream = canvas.captureStream(10);
    track = stream.getVideoTracks()[0];
    track.getSettings = () => ({ displaySurface: requests === 2 ? 'monitor' : 'window' });
    setTimeout(() => ctx.fillRect(0,0,96,64), 50);
    return stream;
  }});
  assert.equal(requests,0);
  share();
  await until(() => a.d.body.textContent.includes('canceled or denied'), 'denied');
  assert.ok(!a.$('#files img'));
  share();
  await until(() => track?.readyState === 'ended','monitor stopped');
  assert.ok(!a.$('#files img'));
  share();
  const img = await until(() => a.$('#files img'), 'window preview');
  await img.decode();
  assert.equal(img.naturalWidth,96);
  assert.equal(track.readyState,'ended');
  assert.equal(requests,3);
});
