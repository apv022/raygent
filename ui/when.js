// Schedule times in words, and the form's choices as schedule text. No DOM, no network.
// The runner takes a five-field cron line, an interval such as 6h, or one RFC 3339 time.

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const DAY3 = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 };
const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];

/** at writes a time of day the way this browser does: "7:00 AM" or "07:00". */
export function at(h, m, locale) {
  return new Date(2026, 0, 1, h, m).toLocaleTimeString(locale, { hour: 'numeric', minute: '2-digit' });
}
const nth = (n) => n + (n % 10 === 1 && n !== 11 ? 'st' : n % 10 === 2 && n !== 12 ? 'nd' : n % 10 === 3 && n !== 13 ? 'rd' : 'th');
const list = (a) => (a.length < 2 ? a.join('') : a.slice(0, -1).join(', ') + ' and ' + a.at(-1));

function field(f, names) {
  const out = [];
  for (const p of f.split(',')) {
    const m = /^([a-z\d]+)(?:-([a-z\d]+))?$/i.exec(p);
    if (!m) return null;
    const num = (x) => (/^\d+$/.test(x) ? +x : names?.[x.slice(0, 3).toLowerCase()]);
    const a = num(m[1]), b = m[2] === undefined ? a : num(m[2]);
    if (a === undefined || b === undefined || b < a) return null;
    for (let i = a; i <= b; i++) out.push(i);
  }
  return out;
}

/** interval says "every 6 hours" for a Go duration, or '' when it is not one. */
export function interval(s) {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/.exec(s);
  if (!m || !(m[1] || m[2] || m[3])) return '';
  const min = (+m[1] || 0) * 60 + (+m[2] || 0);
  if (+m[3] || !min) return '';
  if (min % 1440 === 0) return min === 1440 ? 'Every 24 hours' : `Every ${min / 1440} days`;
  if (min % 60 === 0) return min === 60 ? 'Every hour' : `Every ${min / 60} hours`;
  if (min < 60) return min === 1 ? 'Every minute' : `Every ${min} minutes`;
  return `Every ${Math.floor(min / 60)} h ${min % 60} min`;
}

/** words says a schedule in plain language: "Weekdays at 7:00 AM". What it can't say it shows as written. */
export function words(when, { kind = '', locale, zone, now = new Date() } = {}) {
  if (kind) return `When “${kind.replace(/[_-]+/g, ' ')}” happens`;
  const s = String(when || '').trim();
  if (!s) return 'No time set';
  const every = interval(s);
  if (every) return every;
  if (/^\d{4}-\d\d-\d\dT/.test(s)) {
    const d = new Date(s);
    if (Number.isNaN(+d)) return s;
    const opts = { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', ...(zone ? { timeZone: zone } : {}) };
    if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
    try { return 'Once, ' + d.toLocaleString(locale, opts); } catch { return 'Once, ' + d.toLocaleString(locale); }
  }
  const f = s.split(/\s+/);
  if (f.length !== 5) return s;
  const [mi, h, dom, mon, dow] = f;
  if (/^\*\/\d+$/.test(mi) && h === '*' && dom === '*' && mon === '*' && dow === '*') return interval(mi.slice(2) + 'm') || s;
  if (/^\d+$/.test(mi) && h === '*' && dom === '*' && mon === '*' && dow === '*') return +mi ? `Every hour at ${mi} past` : 'Every hour';
  if (/^\d+$/.test(mi) && /^\*\/\d+$/.test(h) && dom === '*' && mon === '*' && dow === '*') return +mi ? s : interval(h.slice(2) + 'h') || s;
  const hours = field(h), mins = field(mi);
  if (!hours || !mins || mins.length !== 1 || hours.length > 6) return s;
  const time = ' at ' + list(hours.map((x) => at(x, mins[0], locale)));
  if (mon !== '*' && !field(mon)) return s;
  const inMonth = mon === '*' ? '' : ' in ' + list(field(mon).map((m) => MONTHS[m - 1]));
  if (dow === '*' && dom === '*') return 'Every day' + inMonth + time;
  if (dow === '*') {
    const d = field(dom);
    if (!d) return s;
    return (inMonth && d.length === 1 && field(mon).length === 1 ? `Every year on ${MONTHS[field(mon)[0] - 1]} ${d[0]}` : `Monthly on the ${list(d.map(nth))}${inMonth}`) + time;
  }
  if (dom !== '*') return s;
  const raw = field(dow, DAY3);
  if (!raw) return s;
  const days = [...new Set(raw.map((x) => x % 7))].sort((a, b) => ((a + 6) % 7) - ((b + 6) % 7));
  const key = [...days].sort().join('');
  if (key === '0123456') return 'Every day' + inMonth + time;
  if (key === '12345') return 'Weekdays' + inMonth + time;
  if (key === '06') return 'Weekends' + inMonth + time;
  return (days.length === 1 ? `${DAYS[days[0]]}s` : list(days.map((d) => DAYS[d].slice(0, 3)))) + inMonth + time;
}

/** relative says how far off a time is: "in 9 h", "2 h ago". */
export function relative(t, now = Date.now()) {
  const ms = +new Date(t) - now, a = Math.abs(ms), m = Math.round(a / 60000);
  const s = m < 1 ? 'a moment' : m < 60 ? `${m} min` : m < 48 * 60 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
  return ms >= 0 ? 'in ' + s : s + ' ago';
}

/** toWhen turns the form's choices into the runner's text; it throws a sentence when something is missing. */
export function toWhen({ repeat, time, day, date, every, unit, cron }) {
  if (repeat === 'cron') {
    if (String(cron || '').trim().split(/\s+/).length !== 5) throw new Error('A cron line has five parts, such as 0 7 * * 1-5.');
    return cron.trim();
  }
  if (repeat === 'every') {
    const n = Math.floor(+every);
    if (!(n > 0)) throw new Error('Choose how often, at least every minute.');
    return n + (unit === 'm' ? 'm' : 'h');
  }
  const m = /^(\d{1,2}):(\d\d)$/.exec(time || '');
  if (!m) throw new Error('Choose a time.');
  const [h, mi] = [+m[1], +m[2]];
  if (repeat === 'once') {
    const d = new Date(`${date}T${time}`);
    if (!date || Number.isNaN(+d)) throw new Error('Choose a date.');
    if (+d <= Date.now()) throw new Error('That time has passed. Choose a later one.');
    return d.toISOString().replace(/\.\d+Z$/, 'Z');
  }
  return `${mi} ${h} * * ${repeat === 'weekdays' ? '1-5' : repeat === 'weekly' ? +day : '*'}`;
}

/** fromWhen is the other way round: what the form should show for a schedule. */
export function fromWhen(when) {
  const s = String(when || '').trim();
  const iv = /^(\d+)(h|m)(?:0m)?(?:0s)?$/.exec(s);
  if (iv) return { repeat: 'every', every: iv[1], unit: iv[2] };
  if (/^\d{4}-/.test(s)) {
    const d = new Date(s), p = (n) => String(n).padStart(2, '0');
    if (!Number.isNaN(+d)) return { repeat: 'once', date: `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`, time: `${p(d.getHours())}:${p(d.getMinutes())}` };
  }
  const c = /^(\d+) (\d+) \* \* (\*|1-5|[0-7])$/.exec(s);
  if (c) return { repeat: c[3] === '*' ? 'daily' : c[3] === '1-5' ? 'weekdays' : 'weekly', time: c[2].padStart(2, '0') + ':' + c[1].padStart(2, '0'), day: c[3] === '*' || c[3] === '1-5' ? '1' : String(+c[3] % 7) };
  return s ? { repeat: 'cron', cron: s } : { repeat: 'daily', time: '07:00', day: '1' };
}
