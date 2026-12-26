// The one place that knows how the page steers a running chat: background processes, full logs,
// offers and continuing paused work. All are owner-only; a runner without one answers 501 (or
// not_implemented for the action raygent.offer), which reaches the caller as err.missing.
//
//   POST /api/processes  {session, op, id?, after?, max?, input?, cols?, rows?}
//        op: list | read | input | resize | interrupt | stop
//        → {processes: [{id, session, command, state, pty, exit_code, started, ended, bytes, tail}],
//           text, from, next, size}
//   POST /api/tool-log   {session, call, after?, max?}   → {text, from, next, size}
//   POST /api/resume     {session}                       → {ok: true}

import { call } from '/sol.js';

async function post(path, body) {
  let res;
  try {
    res = await fetch(path, { method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(body) });
  } catch { throw new Error('The runner can’t be reached.'); }
  if (res.ok) return res.json();
  const err = new Error((await res.text().catch(() => '')).trim().slice(0, 300) || 'The runner refused that.');
  err.missing = res.status === 501 || res.status === 404;
  throw err;
}

export const processes = {
  list: (session = '') => post('/api/processes', { session, op: 'list' }).then((v) => v.processes || []),
  read: (session, id, after = -65536, max = 262144) => post('/api/processes', { session, op: 'read', id, after, max }),
  input: (session, id, input) => post('/api/processes', { session, op: 'input', id, input }),
  resize: (session, id, cols, rows) => post('/api/processes', { session, op: 'resize', id, cols, rows }),
  interrupt: (session, id) => post('/api/processes', { session, op: 'interrupt', id }),
  stop: (session, id) => post('/api/processes', { session, op: 'stop', id }),
};
export const toolLog = (session, call, after = -65536, max = 262144) => post('/api/tool-log', { session, call, after, max });
export async function answerOffer(session, offer, accept) {
  try { return (await call('raygent.offer', { session, offer, answer: accept ? 'accept' : 'decline' })).offer; }
  catch (e) { e.missing = e.code === 'not_implemented'; throw e; }
}
export const resumeWork = (session) => post('/api/resume', { session });
