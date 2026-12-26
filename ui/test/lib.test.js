// Tests for ui/lib.js: the timeline reducer, the markdown renderer and helpers. Run with
// `make browser-test` (headless Firefox, no Node).
import { test, assert } from '/kit/testing.js';
import { Timeline, markdown, modeOf, artifactFileName, speakable, speechParts, agentName, agentIcon, spokenPrompt, unspoken, VOICE_TAG, runnerLabel, turnLabel, turnModel, clampPane, diffLines, changeGroups, taskChangeCount, handoff, fileBlock, splitAttachments, fileSize, artifactSegments, patchOf, Catalogs, pickerOptions, libraryTimeline, libraryPrompt, webLinks } from '../lib.js';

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

test('speakable keeps code, tables and links on screen', () => {
  const s = speakable('## Plan\n\n- **Run** `make check`\n\n```sh\nrm -rf /\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nSee [the docs](https://x.example/y) or https://z.example.');
  assert.ok(!s.includes('rm -rf'), s);
  assert.ok(!s.includes('|'), s);
  assert.ok(!s.includes('https://'), s);
  assert.ok(!s.includes('**') && !s.includes('#') && !s.includes('`'), s);
  assert.ok(s.includes('Run make check'), s);
  assert.ok(s.includes('code on the screen') && s.includes('table on the screen') && s.includes('the docs'), s);
  assert.ok(speakable('word. '.repeat(400)).endsWith('The rest is on the screen.'));
});

test('speechParts keeps every word and breaks at spaces within the engine limit', () => {
  const text = 'word '.repeat(300).trim();
  const parts = speechParts(text);
  assert.ok(parts.length > 1);
  assert.ok(parts.every((p) => Array.from(p).length <= 330 && !p.startsWith(' ') && !p.endsWith(' ')));
  assert.equal(parts.join(' '), text);
  assert.deepEqual(speechParts('  '), []);
  assert.deepEqual(speechParts('Sure, I can do that. ' + 'More words here. '.repeat(3)), ['Sure, I can do that.', 'More words here. '.repeat(3).trim()], 'the first sentence goes first');
  assert.deepEqual(speechParts("The meeting starts at ten. Your notes are ready for review. We can go over the schedule together.", true), ["The meeting starts at ten.", "Your notes are ready for review.", "We can go over the schedule together."]);
  assert.deepEqual(speechParts('Hi. Then more.'), ['Hi. Then more.'], 'too short to split');
});

test('a spoken prompt carries the call mark, which the screen takes off again', () => {
  const p = spokenPrompt('What is on today?');
  assert.ok(p.endsWith('\n\n' + VOICE_TAG));
  assert.deepEqual(unspoken(p), { text: 'What is on today?', spoken: true });
  assert.deepEqual(unspoken('typed ' + VOICE_TAG), { text: 'typed ' + VOICE_TAG, spoken: false });
});

test('agentIcon takes only a PNG data URL', () => {
  assert.equal(agentIcon(null), '/icon.svg');
  assert.equal(agentIcon({ agent_icon: 'data:image/png;base64,AAAA' }), 'data:image/png;base64,AAAA');
  assert.equal(agentIcon({ agent_icon: 'javascript:alert(1)' }), '/icon.svg');
  assert.equal(agentIcon({ agent_icon: 'data:image/svg+xml;base64,AAAA' }), '/icon.svg');
});

test('agentName falls back to Raygent', () => {
  assert.equal(agentName(null), 'Raygent');
  assert.equal(agentName({ agent_name: '  ' }), 'Raygent');
  assert.equal(agentName({ agent_name: ' Juno ' }), 'Juno');
});

const ws = (extra = {}) => ({
  dir: '/w', repo: '/w', branch: 'main', head: '4f2c1a9e0b7d',
  files: [
    { path: 'a.go', status: 'modified', origin: 'task' },
    { path: 'n.go', status: 'untracked', origin: 'task' },
    { path: 'b.md', status: 'modified', origin: 'both' },
    { path: 'c.png', status: 'modified', origin: 'before' },
  ],
  since: { time: '2026-12-13T00:00:00Z', head: '4f2c1a9e0b7d', branch: 'main' },
  ...extra,
});

test('diff lines are classified', () => {
  const kinds = diffLines('--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n ctx\n-old\n+new\n\\ No newline at end of file\n').map((l) => l.kind);
  assert.deepEqual(kinds, ['meta', 'meta', 'hunk', 'ctx', 'del', 'add', 'meta']);
  assert.deepEqual(diffLines(''), []);
});

test('changes are grouped by where they came from', () => {
  const g = changeGroups(ws());
  assert.equal(g.task.length, 2);
  assert.equal(g.both.length, 1);
  assert.equal(g.before.length, 1);
  assert.equal(taskChangeCount(ws()), 3, 'the bar counts the task\'s own changes');
  const plain = { repo: '/w', files: [{ path: 'a', status: 'modified' }, { path: 'b', status: 'deleted' }] };
  assert.equal(changeGroups(plain).all.length, 2);
  assert.equal(taskChangeCount(plain), 2, 'without a starting point every change counts');
});

test('the handoff says only what the folder shows', () => {
  const h = handoff(ws());
  const text = h.lines.join(' ');
  assert.ok(text.includes('On main at 4f2c1a9.'), text);
  assert.ok(text.includes('3 files changed in this task.'), text);
  assert.ok(text.includes('1 file already had your changes and was changed again.'), text);
  assert.ok(text.includes('1 earlier change was left as it was.'), text);
  assert.ok(text.includes('Nothing was committed.'), text);
  assert.equal(h.files.length, 3);
  const moved = handoff(ws({ head: '9999999aaaa', since: { head: '4f2c1a9e0b7d', head_moved: true, cleaned: ['tmp.txt'] } })).lines.join(' ');
  assert.ok(moved.includes('The branch moved during this task (4f2c1a9 to 9999999)') && !moved.includes('Nothing was committed'), moved);
  assert.ok(moved.includes('1 file that had changes before is back to the last commit.'), moved);
  assert.equal(handoff({ repo: '', files: [] }), null, 'no repository, no handoff');
  assert.equal(handoff({ repo: '/w', files: [], since: { unreadable: true } }), null, 'no starting point, no handoff');
});

test('attached files round-trip through the prompt', () => {
  const tricky = 'before\n```js\nx()\n```\nafter';
  const prompt = [fileBlock('a.md', tricky), fileBlock('b.txt', 'plain')].join('\n\n') + '\n\nWhat do these say?';
  const { files, text } = splitAttachments(prompt);
  assert.equal(files.length, 2);
  assert.equal(files[0].name, 'a.md');
  assert.equal(files[0].text, tricky, 'a file with its own code fence stays whole');
  assert.equal(files[1].text, 'plain');
  assert.equal(text, 'What do these say?');
  // The old format, three backticks, still reads.
  const old = splitAttachments('File: n.txt\n```\nhello\n```\n\nsummarise');
  assert.equal(old.files[0].text, 'hello');
  assert.equal(old.text, 'summarise');
  assert.deepEqual(splitAttachments('File: but no fence').files, []);
  assert.equal(fileSize(900), '900 B');
  assert.equal(fileSize(2048), '2.0 KB');
  assert.equal(fileSize(300 * 1024), '300 KB');
});

test('artifact blocks in a reply fold away, and a streaming one says what is being written', () => {
  const reply = 'Here it is.\n\n```artifact html "Wave"\n<p>x</p>\n```\n\nMove the sliders.';
  const segs = artifactSegments(reply);
  assert.deepEqual(segs.map((s) => s.kind), ['text', 'artifact', 'text']);
  assert.equal(segs[1].title, 'Wave');
  assert.equal(segs[1].type, 'html');
  assert.equal(segs[1].done, true);
  assert.ok(!segs.some((s) => s.kind === 'text' && s.text.includes('<p>')), 'the content is never shown as text');
  const nested = artifactSegments('````artifact markdown Notes\n```js\nx\n```\nmore\n````\nafter');
  assert.equal(nested.length, 2);
  assert.equal(nested[1].text, 'after');
  const streaming = artifactSegments('Making it.\n```artifact html Wave\n<div>half');
  assert.equal(streaming[1].done, false);
  assert.equal(streaming.length, 2);
  assert.equal(artifactSegments('```python\nprint(1)\n```').length, 1, 'ordinary code stays text');
  assert.ok(speakable(reply).includes('Wave is on the screen'));
  assert.ok(!speakable(reply).includes('<p>'));
});

test('a patch holds the text diffs and names what it leaves out', () => {
  const p = patchOf([
    { path: 'a.go', text: 'diff --git a/a.go b/a.go\n@@ -1 +1 @@\n-x\n+y' },
    { path: 'logo.png', binary: true },
    { path: 'big.txt', text: '@@', truncated: true },
    { path: 'new.txt', text: '--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+hi\n' },
  ]);
  assert.equal(p.text, 'diff --git a/a.go b/a.go\n@@ -1 +1 @@\n-x\n+y\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+hi\n');
  assert.deepEqual(p.skipped, ['logo.png', 'big.txt']);
});

test('catalogs drop late answers after a provider change', async () => {
  const pending = [];
  const cats = new Catalogs((args) => new Promise((resolve) => pending.push({ args, resolve })));
  const a = cats.load('main', 'http://a/v1/');
  cats.select('main', 'http://b/v1');
  const b = cats.load('main', 'http://b/v1');
  assert.equal(pending[0].args.base_url, 'http://a/v1');
  pending[1].resolve({ models: ['b-1'] });
  assert.equal(await b, true);
  pending[0].resolve({ models: ['a-1'] });
  assert.equal(await a, false, 'the answer for the earlier endpoint is dropped');
  assert.deepEqual(cats.state.main.models, ['b-1']);
  // Roles are independent; a second request for the same endpoint wins over the first.
  const c1 = cats.load('cheap', 'http://a/v1'), c2 = cats.load('cheap', 'http://a/v1', 'k');
  assert.equal(pending[3].args.key, 'k');
  pending[3].resolve({ models: ['a-2'] });
  pending[2].resolve({ models: ['a-old'] });
  assert.equal(await c2, true);
  assert.equal(await c1, false);
  assert.deepEqual(cats.state.cheap.models, ['a-2']);
  assert.deepEqual(cats.state.main.models, ['b-1']);
  // Errors keep their kind.
  const e = cats.load('main', 'http://b/v1');
  pending[4].resolve({ models: [], error: 'refused', auth: true });
  await e;
  assert.ok(cats.state.main.auth && cats.state.main.error === 'refused');
});

test('picker options keep the saved model and offer what was typed', () => {
  assert.deepEqual(pickerOptions(['x-1', 'x-2'], 'saved-1').map((o) => o.id), ['saved-1', 'x-1', 'x-2']);
  assert.equal(pickerOptions(['x-1', 'saved-1'], 'saved-1').length, 2, 'listed once when the endpoint has it');
  assert.deepEqual(pickerOptions([], 'saved-1').map((o) => o.id), ['saved-1'], 'a failed listing keeps it');
  assert.deepEqual(pickerOptions(['x-1', 'y-1'], '', 'x').map((o) => o.id), ['x-1', 'x']);
  assert.ok(pickerOptions(['x-1'], '', 'my-model').at(-1).typed);
});

test('voice PCM is signed mono 16 kHz WAV with the correct byte length', async () => {
  const {wav} = await import('../voice-audio.js');
  const f = new Float32Array(960).fill(-0.5);
  const b = new DataView(wav([f], 48000));
  assert.equal(b.byteLength, 684);
  assert.equal(b.getUint16(22, true), 1);
  assert.equal(b.getUint32(24, true), 16000);
  assert.equal(b.getUint16(34, true), 16);
  assert.equal(b.getUint32(40, true), 640);
  assert.equal(b.getInt16(44, true), -16384);
});

test('runner labels say whether Raygent can run on a device', () => {
  assert.equal(runnerLabel({ name: 'Laptop', online: true, state: 'ready', model_configured: true }), 'Laptop (ready, model set up)');
  assert.equal(runnerLabel({ name: 'Laptop', online: true, state: 'ready' }), 'Laptop (ready)');
  assert.equal(runnerLabel({ name: 'Tablet', online: true, state: 'no_app' }), 'Tablet (Raygent is not installed)');
  assert.equal(runnerLabel({ name: 'Old', online: false, state: 'offline' }), 'Old (offline)');
  assert.equal(runnerLabel({ name: 'Bare', online: true }), 'Bare');
});

test('pane widths are clamped so the chat stays usable', () => {
  assert.equal(clampPane(100, 200, 480, 1440, 560), 200);
  assert.equal(clampPane(9999, 200, 480, 1440, 560), 480);
  assert.equal(clampPane(400, 200, 480, 900, 560), 340, 'a narrow window leaves 560px for the chat');
  assert.equal(clampPane(400, 200, 480, 600, 560), 200, 'never below the minimum');
  assert.equal(clampPane('abc', 200, 480, 1440, 560), 200);
});

test('a library chat shows each stable message once, in order', () => {
  const msgs = [
    { id: 'a1', kind: 'user', text: 'plan the trip', time: 't1' },
    { id: 'a2', kind: 'assistant', text: 'Here is a plan', time: 't2' },
    { id: 'a2', kind: 'assistant', text: 'Here is a plan', time: 't2' }, // the same message read twice
    { id: 'a3', kind: 'artifact', artifact: { id: 'a-0123456789abcdef', rev: 1, title: 'Plan', kind: 'markdown' }, time: 't3' },
    { id: 'a4', kind: 'error', text: 'model unreachable', time: 't4' },
    { id: 'a5', kind: 'user', text: 'and the budget', time: 't5' },
  ];
  const tl = libraryTimeline(msgs);
  assert.deepEqual(tl.items.map((i) => i.kind), ['user', 'assistant', 'artifact', 'notice', 'user']);
  assert.equal(tl.items[1].text, 'Here is a plan');
  assert.equal(tl.state, 'idle', 'a library chat never shows as running');
  assert.equal(libraryTimeline([]).items.length, 0);
});

test('continuing a library chat quotes it as context and is bounded', () => {
  const msgs = [{ id: '1', kind: 'user', text: 'hi' }, { id: '2', kind: 'assistant', text: 'hello' }, { id: '3', kind: 'error', text: 'x' }];
  const p = libraryPrompt(msgs, 'and now?');
  assert.ok(p.includes('Me: hi') && p.includes('You: hello') && p.endsWith('and now?'));
  assert.ok(!p.includes('x\n'), 'errors are not context');
  assert.equal(libraryPrompt([], 'plain'), 'plain');
  const big = Array.from({ length: 50 }, (_, i) => ({ id: 'm' + i, kind: 'user', text: 'y'.repeat(1900) }));
  assert.ok(libraryPrompt(big, 'z').length < 13500);
});

test('only public HTTP(S) links of an artifact are offered, once each', () => {
  const page = `<a href="https://example.org/docs?a=1&amp;b=2">d</a> <a href='https://example.org/docs?a=1&b=2'>same</a>
    <a href="javascript:alert(1)">x</a> <a href="http://plain.example">http</a> <a href="https://user:pw@evil.example/">cred</a>
    <a href="/relative">r</a> <a href="data:text/html,hi">d</a> <a href="https://b.example/">b</a>`;
  const l = webLinks(page, 'html');
  assert.deepEqual(l.map((x) => x.href), ['https://example.org/docs?a=1&b=2', 'http://plain.example/', 'https://b.example/']);
  assert.deepEqual(webLinks('see [docs](https://example.org/x) and [no](javascript:1) [p](http://a.b)', 'markdown').map((x) => x.host), ['example.org', 'a.b']);
  assert.equal(webLinks('', 'html').length, 0);
  assert.equal(webLinks(Array.from({ length: 40 }, (_, i) => `<a href="https://h${i}.example/">x</a>`).join(''), 'html').length, 12);
});

test('host and phone retain the last model until the next request and its usage arrive', () => {
  const host = new Timeline(), phone = new Timeline();
  for (const tl of [host, phone]) {
    tl.apply(ev(1, 'user', {text:'hello'}));
    tl.apply(ev(2, 'usage', {usage:{role:'main', model:'provider/luna'}}));
    tl.apply(ev(3, 'usage', {usage:{role:'compaction', model:'cheap'}}));
    assert.equal(turnLabel(tl.items,'desk',true),'provider/luna · desk');
    assert.equal(turnLabel(tl.items,'desk',false),'Offline · desk');
    tl.apply(ev(4, 'user', {text:'next'}));
    assert.equal(turnLabel(tl.items,'desk',true,true),'provider/luna · desk');
    assert.ok(turnModel(tl.items).previous);
    tl.apply(ev(5, 'model_start', {text:'requested/next'}));
    assert.equal(turnLabel(tl.items,'desk',true,true),'requested/next · desk');
    assert.ok(turnModel(tl.items).requested);
    tl.apply(ev(6, 'usage', {usage:{role:'main', model:'second'}}));
    assert.equal(turnLabel(tl.items,'desk',true),'second · desk');
  }
});

test('follow-up pickup requires host confirmation and failure retains retry text', () => {
  const tl = new Timeline();
  tl.apply(ev(1,'queued',{text:'next'}));
  tl.apply(ev(2,'user',{text:'next'}));
  assert.ok(tl.items[0].text.includes('Queued'));
  tl.apply(ev(3,'pickup',{text:'next'}));
  assert.equal(tl.items[0].text,'Picked up');
  tl.apply(ev(4,'queued',{text:'again'}));
  tl.apply(ev(5,'waiting',{text:'again'}));
  assert.equal(tl.items.at(-1).retry,'again');
});

test('identical queued messages match by request ID after reconnect', () => {
  const tl = new Timeline();
  tl.apply(ev(1,'queued',{text:'same',request_id:'a'}));
  tl.apply(ev(2,'queued',{text:'same',request_id:'b'}));
  tl.apply(ev(3,'pickup',{text:'same',request_id:'b'}));
  assert.ok(tl.items[0].pending);
  assert.equal(tl.items[1].text,'Picked up');
  tl.apply(ev(4,'waiting',{text:'review',request_id:'c'}));
  assert.equal(tl.items.at(-1).retry,'review');
});

test('reply links keep URLs out of emphasis and untrusted markup out of the DOM', () => {
  const box = document.createElement('div');
  box.innerHTML = markdown('[**Ra**](https://example.org/**docs**?a=1&b=2) <img src=x> ' +
    '[bad](javascript:1) [file](file:///x) [user](https://name@example.org/) ' +
    '`https://example.org/code` https://example.org/end.');
  assert.equal(box.querySelectorAll('a').length, 2);
  assert.equal(box.querySelector('a').href, 'https://example.org/**docs**?a=1&b=2');
  assert.equal(box.querySelector('a strong').textContent, 'Ra');
  assert.equal(box.querySelectorAll('a')[1].href, 'https://example.org/end');
  assert.ok(!box.querySelector('img'));
});

test('only bounded local PNG previews render and remote images stay links', () => {
  const box = document.createElement('div');
  const png = document.createElement('canvas').toDataURL();
  const text = '![Ra " onerror="bad](' + png + ') ![second](' + png + ') ' +
    '![remote](https://example.org/test.png) ![unsafe](data:image/svg+xml;base64,AAAA)';
  box.innerHTML = markdown(text);
  assert.ok(!box.querySelector('img'));
  box.innerHTML = markdown(text, {remaining:1});
  assert.equal(box.querySelectorAll('img').length, 1);
  assert.equal(box.querySelector('img').src, png);
  assert.ok(!box.querySelector('[onerror]'));
  assert.equal(box.querySelector('a').href, 'https://example.org/test.png');
  assert.ok(box.textContent.includes('Image unavailable'));
  const huge = png.split(',')[0] + ',' + btoa(atob(png.split(',')[1]).slice(0,16) +
    '\xff\xff\xff\xff' + atob(png.split(',')[1]).slice(20));
  box.innerHTML = markdown('![huge](' + huge + ')', {remaining:1});
  assert.ok(!box.querySelector('img'));
});

test('echo-cancelled playback ignores the room floor and retains interruption frames', async () => {
  const {CallAudio} = await import('../voice-audio.js');
  const audio = Object.create(CallAudio.prototype);
  Object.assign(audio, {native:true, echo:true, captureGeneration:0});
  let trigger;
  audio.monitor(frames => { trigger = frames; }, true);
  const feed = (n, v) => { for (let i=0; i<n; i++) audio.frame(new Float32Array(320).fill(v)); };
  feed(180, .04);
  assert.ok(!trigger, 'steady background');
  feed(7, .1);
  assert.ok(!trigger, 'too short');
  feed(1, .1);
  assert.equal(trigger.length, 18);
  assert.equal(trigger.filter(frame => frame[0] > .08).length, 8);
});

test('public links exclude local names, numeric hosts, credentials and executable URLs', () => {
  for (const url of ['http://localhost/', 'https://x.local.', 'https://a.internal', 'https://127.1', 'http://2130706433', 'http://[::1]', 'https://me@example.org', 'https://example.org/?access_token=private', 'data:text/html,x', 'javascript:alert(1)']) {
    assert.ok(!markdown('[bad](' + url + ')').includes('<a '), url);
    assert.equal(webLinks('<a href="' + url + '">bad</a>', 'html').length, 0);
  }
});

import { LiveCall } from '../live.js';

test('Live timer releases capture before close confirmation and ignores late work', () => {
  const messages = [], ended = [];
  let released = false;
  const session = new LiveCall(()=>{}, message=>ended.push(message));
  session.channel = {readyState:'open',send:m=>messages.push(JSON.parse(m)),close(){}};
  session.stream = {getTracks:()=>[{stop(){ released = true; }}]};
  session.receive({type:'session.started'});
  session.startedAt = Date.now() - 300001;
  session.startedClock = performance.now();
  session.updateTime();
  assert.ok(released);
  session.receive({type:'session.delegation.created',event_id:'late',delegation:{id:'task',target:'client'}});
  assert.ok(!session.request);
  session.stop();
  assert.equal(messages.length,1);
  assert.equal(messages[0].type,'session.close');
  session.receive({type:'session.closed',usage:{seconds:300}});
  assert.ok(ended[0].includes('300 seconds'));
  session.finish('late disconnect');
  assert.equal(ended.length,1);
});

test('Live reports only allowlisted task receipts once and cannot approve work', () => {
  const sent = [];
  const session = new LiveCall(()=>{},()=>{});
  session.channel = {readyState:'open',send:m=>sent.push(JSON.parse(m)),close(){}};
  session.receive({type:'session.started'});
  session.receive({type:'session.delegation.created',event_id:'1',delegation:{target:'client',id:'opaque',command:'never run'}});
  session.status('untrusted output');
  session.status('running');
  session.status('running');
  session.status('completed');
  assert.equal(sent.length,2);
  assert.equal(sent[0].type,'session.thinking.append');
  assert.equal(sent[1].type,'session.commentary.append');
  assert.equal(sent[1].delegation_id,'opaque');
  assert.ok(!JSON.stringify(sent).includes('untrusted'));
  session.finish('disconnected');
  session.status('failed');
  assert.equal(sent.length,2);
});

test('Live closes idle sessions even when the user has muted the mic', () => {
  const sent = [];
  const session = new LiveCall(()=>{},()=>{});
  session.channel = {readyState:'open',send:m=>sent.push(JSON.parse(m)),close(){}};
  session.receive({type:'session.started'});
  session.startedClock = performance.now() - 100000;
  session.startedAt = Date.now() - 100000;
  session.lastActivity = performance.now() - 91000;
  session.updateTime();
  assert.equal(sent[0].type,'session.close');
  session.finish('closed');
});
