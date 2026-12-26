// The start of a new chat: what needs the owner, what is running, what comes next, and where
// they were. Nothing here is made up; an empty part is left out.
import { projectOf, recentProjects, work } from '/context.js';
import { agentIcon, agentName, listTime } from '/lib.js';
import { nextSchedule } from '/schedules.js';
import { html } from '/sol.js';
import { state } from '/state.js';
import { relative } from '/when.js';

const row = (attr, lead, title, sub) => html`<button type="button" class="home-row" ${attr}>${lead}<span class="home-t">${title}</span><span class="home-s">${sub}</span></button>`;
const base = (p) => String(p).replace(/\/+$/, '').split('/').pop();

export function homeHTML() {
  if (state.mode === 'coder') {
    return html`<div class="hello"><h2>What should Coder work on?</h2><p class="why">${projectOf() ? html`In <code>${projectOf()}</code>. ` : ''}Nothing runs until you send.</p></div>`;
  }
  const w = work(), next = nextSchedule();
  const busy = w.running.map((s) => ({ s, n: s.plan?.batch ? `${s.plan.batch.done} of ${s.plan.batch.total}` : s.plan?.items?.find((x) => x.status === 'active')?.text || 'Working' }));
  const rows = [
    ...w.waiting.slice(0, 3).map((s) => row(html`data-go="${s.id}"`, html`<span class="dot dot-wait"></span>`, s.title, 'Needs your answer')),
    ...busy.slice(0, 3).map(({ s, n }) => row(html`data-go="${s.id}"`, html`<span class="spin"></span>`, s.title, n)),
    ...w.paused.slice(0, 2).map((s) => row(html`data-go="${s.id}"`, html`<span class="dot dot-pause"></span>`, s.title, 'Paused')),
    ...(next ? [row(html`data-open-schedules`, html`<sol-icon name="clock"></sol-icon>`, next.title, relative(next.next))] : []),
    ...recentProjects().slice(0, 2).map((s) => row(html`data-go-project="${s.project}"`, html`<sol-icon name="folder"></sol-icon>`, base(s.project), 'Last used ' + listTime(s.updated))),
  ];
  return html`<div class="hello"><img class="hello-face" src="${agentIcon(state.settings)}" alt=""><h2>${agentName(state.settings)}</h2></div>
    ${rows.length ? html`<div class="home">${rows}</div>` : ''}`;
}
