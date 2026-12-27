// The one shared state of the page, and the small helpers every module uses.
import { toast } from '/kit/kit.js';
import { Timeline } from '/lib.js';
import { raw } from '/sol.js';

export const $ = (id) => document.getElementById(id);
export const $app = $('app'), $sessions = $('sessions'), $timeline = $('timeline'), $scroll = $('scroll');
export const $who = $('who'), $text = $('text'), $cancel = $('cancel'), $notes = $('notes');
export const startingCoders = new Set();
export const state = {
  sessions: [],
  sessionsErr: null,
  sessionsLoaded: false,
  lib: { chats: [], stale: false, error: '', loaded: false }, // the shared chat library (Drive), read whatever runner is selected
  libChat: null, // the open chat when it is only in the library: { id, title, messages, stale, error }
  cur: decodeURIComponent(location.hash.slice(1)) || null, // session id; null = a new chat
  tl: new Timeline(),
  gen: 0,
  es: null,
  retry: 0,
  online: true,
  open: new Set(), // keys of expanded details
  busy: new Set(), // confirmation ids being answered
  status: null,
  learned: null,
  settings: null,
  ruleSel: '',
  explainCall: '',
  explainOut: '',
  sending: false,
  q: '',
  renaming: null,
  showArchived: false, // the list shows archived chats instead of the others
  // Chat uses available runner tools. Coder requires an explicit mode change.
  mode: 'chat',
  filter: 'all', // the list shows all, chat or coder
  planOpen: false, // the plan strip shows its checklist
  draftModel: '', // the model a new chat will start with; empty is the runner's own
  draftEffort: '',
  draftPlace: null, // { location, access } a new chat or task will start with; null is the runner's own
  grantInfo: null, // raygent.grants: each grant and whether it works on this node
  assistantPrompt: false, // the draft came from the phone's assistant gesture
  deliveredSchedule: null, // { id, notice }: a schedule result not yet seen
  tabs: [], // open artifact tabs of the canvas: { id, rev, title, kind, source }
  canvas: null, // { id, rev, meta, content, source } for an artifact, { changes: true, path, diff } for changes
  arts: [], // this session's artifacts
  ws: null, // the Coder working folder: raygent.workspace for the open session, or { error }
};

export const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
export const enc = encodeURIComponent;
export const removedLib = new Set(); // A completed delete wins over a library response already in flight.
// Chats that are in the shared library but not on the selected runner (a runner that is offline,
// another device's chat). A chat the runner has is shown from the runner, never twice.
export function libOnly() {
  const have = new Set(state.sessions.map((s) => s.id));
  return state.lib.chats.filter((c) => !have.has(c.chat) && !removedLib.has(c.chat)).map((c) => ({
    id: c.chat, title: c.title, updated: c.updated, archived: !!c.archived, owner: c.device, mode: c.mode, state: 'idle', library: true,
  }));
}

export const allSessions = () => state.sessions.concat(libOnly()).sort((a, b) => Date.parse(b.updated || 0) - Date.parse(a.updated || 0));
export const info = () => allSessions().find((s) => s.id === state.cur) || null;
export const isOpen = (k) => (state.open.has(k) ? raw('open') : '');
