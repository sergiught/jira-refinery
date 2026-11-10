// Tiny observable state. localStorage access is always guarded.
export function lsGet(k) {
  try {
    return localStorage.getItem(k);
  } catch (_) {
    return null;
  }
}
function lsSet(k, v) {
  try {
    localStorage.setItem(k, v);
  } catch (_) {
    /* storage unavailable */
  }
}

const ratio = parseFloat(lsGet("dividerRatio"));

export const state = {
  view: lsGet("view") === "noepic" ? "noepic" : "epics",
  noEpic: { rows: [], loaded: false },
  ticked: new Set(),
  neFilter: "",
  neSort: ["priority", "type"].includes(lsGet("neSort")) ? lsGet("neSort") : "created",
  attachTarget: null,
  draftSeed: null, // one-shot seed for a new blank draft
  epicPrefill: null, // {title, description_md} from an accepted suggestion
  epicKey: null,
  ticketKey: null,
  draftId: null,
  groupBy: ["none", "priority", "size", "status", "assignee"].includes(lsGet("groupBy")) ? lsGet("groupBy") : "none",
  search: "",
  weakOnly: lsGet("weakOnly") === "1",
  summaryOpen: lsGet("summaryOpen") === "1",
  dividerRatio: ratio > 0.1 && ratio < 0.9 ? ratio : 0.6,
  epics: [],
  epicsLoaded: false,
  groups: [],
  assess: { running: false, epics: {} }, // from /api/assess/status and assess.progress
};

const subs = new Set();
export function subscribe(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}

// set merges a patch, persists persisted keys, and notifies subscribers with the changed keys.
export function set(patch) {
  const changed = Object.keys(patch).filter((k) => state[k] !== patch[k]);
  if (!changed.length) return;
  Object.assign(state, patch);
  if (changed.includes("epicKey")) lsSet("epicKey", state.epicKey || "");
  if (changed.includes("view")) lsSet("view", state.view);
  if (changed.includes("neSort")) lsSet("neSort", state.neSort);
  if (changed.includes("groupBy")) lsSet("groupBy", state.groupBy);
  if (changed.includes("summaryOpen")) lsSet("summaryOpen", state.summaryOpen ? "1" : "0");
  if (changed.includes("weakOnly")) lsSet("weakOnly", state.weakOnly ? "1" : "0");
  if (changed.includes("dividerRatio")) lsSet("dividerRatio", String(state.dividerRatio));
  subs.forEach((f) => f(changed));
}

// Hooks for Task 14 (Claude pane, assessments). Assign functions here.
export const hooks = {
  assessEpic: null, // (epicKey) => void
  assessAll: null, // () => void
  onSelection: null, // ({epicKey, ticketKey}) => void
  onData: null, // () => void, after epics or ticket groups reload (titles may have arrived)
  onEvent: () => {}, // (type, data) => void, called for every SSE event
};
