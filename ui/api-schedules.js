// The one place that knows how schedules travel. The rest of the UI uses the shape below, so a
// change of names on the runner is a change to this file only.
//
//   {id, session, title, prompt, when, zone, event, enabled, running, next, last: {at, status, text}|null,
//    history: [{at, status, text}], perDay, used, runs, maxRuns, conditional, node, project, model}
//
// Requests: POST /api/schedules {Op, Device, ID, Revision, Session, Prompt, When, Zone, Kind, Limit,
// SessionTools}. Op is list, create, edit, enable, pause, cancel, run or remove. The answer is the
// whole list again: {Jobs: [...], Status}. Status is the new job's ID after a create.

export class ScheduleError extends Error {}

async function send(q) {
  let res;
  try {
    res = await fetch('/api/schedules', { method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(q) });
  } catch { throw new ScheduleError('The runner can’t be reached.'); }
  if (!res.ok) {
    const text = (await res.text().catch(() => '')).trim();
    throw new ScheduleError(text.length < 200 && text ? text : 'Schedules are not available on this runner.');
  }
  return res.json();
}

const STATUS = [[/^completed|condition check ended/, 'ok'], [/^failed|interrupted|disabled ·/, 'failed'], [/^missed|skipped|expired/, 'missed'], [/^cancel/, 'cancelled'],
  [/^(started|claimed|busy)/, 'running'], [/^pause/, 'paused'], [/^(enabled|saved|approved|event accepted)/, 'note']];

/** entry reads one history line, "2026-12-26T07:00:00Z · completed", or an object with the same facts. */
export function entry(h) {
  if (h && typeof h === 'object') return { at: h.at || h.time || '', status: h.status || 'note', text: h.text || h.status || '' };
  const m = /^(\S+) · (.*)$/s.exec(String(h || '')), text = m ? m[2] : String(h || '');
  return { at: m ? m[1] : '', status: STATUS.find(([re]) => re.test(text))?.[1] || 'note', text };
}

const real = (t) => (t && Date.parse(t) > 0 ? t : '');

/** normal turns a job from the runner into the UI's shape. */
export function normal(j) {
  const history = (j.History || j.history || []).map(entry);
  const last = history.find((h) => ['ok', 'failed', 'missed', 'cancelled'].includes(h.status)) || null;
  const prompt = j.Prompt ?? j.prompt ?? '';
  return {
    id: j.ID ?? j.id, revision: j.Revision ?? j.revision ?? '', session: j.Session ?? j.session ?? '', prompt,
    title: j.Title || j.title || prompt.split(/[\n.!?]/)[0].trim().slice(0, 80) || 'Schedule',
    when: j.When ?? j.when ?? '', zone: j.Zone ?? j.zone ?? '', event: j.Kind ?? j.kind ?? '',
    enabled: !!(j.Enabled ?? j.enabled), running: !!(j.Running ?? j.running) || history[0]?.status === 'running',
    next: (j.Enabled ?? j.enabled) ? real(j.Next ?? j.next) : '', last, history,
    perDay: j.Limit ?? j.limit ?? 1, used: j.Used ?? j.used ?? 0, runs: j.Starts ?? j.starts ?? 0, maxRuns: j.Cap ?? j.cap ?? 0,
    conditional: !!(j.Conditional ?? j.conditional), node: j.Node ?? j.node ?? '', project: j.Project ?? j.project ?? '', model: j.Model ?? j.model ?? '',
  };
}

/** scheduleClient talks about the schedules of one runner ('' is this device's own). */
export function scheduleClient(device = '') {
  const ask = async (Op, s, extra = {}) => {
    const v = await send({ Op, Device: device, ...(s ? { ID: s.id, Revision: s.revision } : {}), ...extra });
    return { items: (v.Jobs || v.jobs || []).map(normal), created: v.Status || v.status || '' };
  };
  const fields = (f) => ({ Session: f.session, Prompt: f.prompt, When: f.event ? '' : f.when, Zone: f.zone, Kind: f.event || '', Limit: Number(f.perDay) || 1 });
  const resume = (s) => ask('enable', s, { SessionTools: true });
  return {
    list: () => ask('list'),
    // The runner saves a schedule switched off; saving from the form means wanting it on.
    async create(f) {
      const made = await ask('create', null, fields(f));
      const s = made.items.find((x) => x.id === made.created) || made.items.at(-1);
      return s && !s.enabled ? resume(s) : made;
    },
    async edit(s, f, on = s.enabled) {
      let cur = s;
      if (cur.enabled) cur = (await ask('pause', cur)).items.find((x) => x.id === s.id) || cur;
      const out = await ask('edit', cur, fields(f));
      const next = out.items.find((x) => x.id === s.id);
      return on && next ? resume(next) : out;
    },
    resume,
    pause: (s) => ask('pause', s),
    cancelRun: (s) => ask('cancel', s),
    runNow: (s) => ask('run', s, { SessionTools: true }),
    async remove(s) {
      let cur = s;
      if (cur.enabled) cur = (await ask('pause', cur)).items.find((x) => x.id === s.id) || cur;
      return ask('remove', cur);
    },
  };
}
