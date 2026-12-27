// The one place that knows how schedules travel: POST /api/automations with a jobs.Action
// {op, id, session, device, limit, spec}, answered with {automations, runs, id, note}
// (internal/jobs/automation.go). The rest of the UI uses the shape normal() returns.

export class ScheduleError extends Error {}

async function send(q) {
  let res;
  try {
    res = await fetch('/api/automations', { method: 'POST', cache: 'no-store', body: JSON.stringify(q),
      headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access', 'X-Raygent-Zone': Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' } });
  } catch { throw new ScheduleError('The runner can’t be reached.'); }
  if (!res.ok) {
    const text = (await res.text().catch(() => '')).trim();
    if (/^schedule unavailable/.test(text)) throw new ScheduleError('This runner keeps no schedules. They need Raygent connected to Sol there.');
    throw new ScheduleError(text && text.length < 300 ? text[0].toUpperCase() + text.slice(1) : 'Schedules are not available on this runner.');
  }
  return res.json();
}

const RUN = { done: 'ok', quiet: 'ok', failed: 'failed', interrupted: 'failed', skipped: 'missed', cancelled: 'cancelled', claimed: 'running', running: 'running' };

/** runOf turns one ledger line into {at, status, text}. */
export function runOf(r) {
  const status = RUN[r.status] || 'note';
  const text = { quiet: 'Nothing to report', done: 'Finished', interrupted: 'Cut off by a restart' }[r.status] || r.status[0].toUpperCase() + r.status.slice(1);
  return { at: r.ended || r.started || r.due || '', status, text: [text, String(r.why || '').replace(new RegExp('^' + r.status + ' · '), ''), r.missed ? `${r.missed} missed` : ''].filter(Boolean).join(' · ') };
}

/** normal is a schedule as the page uses it. */
export function normal(j) {
  const t = j.trigger || {};
  return {
    id: j.id, session: j.session || '', chat: j.session_title || '', title: j.title || 'Schedule', prompt: j.text || '', reminder: j.kind === 'reminder',
    label: t.label ? t.label[0].toUpperCase() + t.label.slice(1) : '', trigger: t, zone: t.zone || '',
    // The clock part as the form writes it; a condition or an event has none.
    when: t.type === 'at' ? t.at || '' : t.type === 'cron' ? t.cron || '' : t.type === 'every' ? t.every || '' : '',
    enabled: ['active', 'running', 'waiting'].includes(j.state), running: j.state === 'running' || j.state === 'waiting', done: j.state === 'done', reason: j.reason || '',
    next: j.next || '', until: j.until || '', last: j.last ? runOf(j.last) : null, runs: j.starts || 0, maxRuns: j.max_runs || 0, today: j.today || 0, perDay: j.per_day || 0,
    quiet: !!j.quiet, node: j.node || '', project: j.project || '', location: j.location || '', access: j.access || '', mode: j.mode || 'chat',
  };
}

/** specOf is the form's answer as a jobs.Spec. */
export function specOf(f) {
  const s = { kind: f.reminder ? 'reminder' : 'work', text: f.prompt, zone: f.zone, title: f.title || '' };
  if (f.event) s.on = 'event:' + f.event;
  else if (/^\d{4}-/.test(f.when)) s.at = f.when;
  else if (/\s/.test(f.when)) s.cron = f.when;
  else if (f.when) s.every = f.when.replace(/h$/, ' hours').replace(/m$/, ' minutes');
  if (+f.perDay) s.per_day = +f.perDay;
  if (+f.maxRuns) s.runs = +f.maxRuns;
  if (!f.reminder) s.quiet = !!f.quiet;
  return s;
}

/** scheduleClient talks about the schedules of one runner ('' is this device's own). */
export function scheduleClient(device = '') {
  const ask = (op, more = {}) => send({ op, ...(device ? { device } : {}), ...more });
  const list = async () => (await ask('list')).automations.map(normal);
  const act = (op) => async (id, more) => { const v = await ask(op, { id, ...more }); return { items: await list(), id: v.id, note: v.note || '' }; };
  return {
    list: async () => ({ items: await list() }),
    history: async (id) => ((await ask('history', { id, limit: 20 })).runs || []).map(runOf),
    create: async (f) => { const v = await ask('create', { session: f.session, spec: specOf(f) }); return { items: await list(), id: v.id, note: v.note || '' }; },
    edit: (id, f) => act('update')(id, { spec: specOf(f) }),
    resume: act('resume'), pause: act('pause'), cancelRun: act('cancel'), runNow: act('run'), remove: act('delete'), place: act('place'),
  };
}
