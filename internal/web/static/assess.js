import { api } from "./api.js";
import { toast as domToast } from "./dom.js";
import { state, hooks } from "./state.js";
import { loadEpics, renderEpics } from "./epics.js";
import { loadTickets } from "./tickets.js";
import { loadNoEpic, renderNoEpic } from "./noepic.js";
import { renderDetail, syncAssessUI, openParentKey } from "./detail.js";

export const ACTIVE = new Set(["queued", "running"]);

const toast = (msg, bad) => domToast(msg, "assess", bad);

function setAssess(running, epics, resync = true) {
  state.assess = { running, epics };
  renderEpics();
  if (state.view === "noepic") renderNoEpic();
  if (resync) syncAssessUI(false);
}

// loadAssessStatus syncs progress from the server; used on load and on every SSE (re)open.
export async function loadAssessStatus() {
  const st = (await api.get("/api/assess/status")) || {};
  const epics = {};
  for (const [k, p] of Object.entries(st.Epics || {})) epics[k] = { done: p.Done, total: p.Total, state: p.State };
  setAssess(!!st.Running, epics);
}

let timer = null;
let noEpicToo = false;
function refreshSoon(noEpic) {
  noEpicToo = noEpicToo || noEpic;
  clearTimeout(timer);
  timer = setTimeout(async () => {
    const withNoEpic = noEpicToo || state.view === "noepic";
    noEpicToo = false;
    try {
      await loadEpics();
      await loadTickets();
      if (!state.ticketKey && !state.draftId) await renderDetail(); // epic overview visible; keep open draft editor
      else if (state.ticketKey && !state.draftId) await syncAssessUI(true); // refresh only the verdict, not the edit box
    } catch (_) {
      /* surfaced by next user action */
    }
    if (withNoEpic) loadNoEpic().catch(() => {});
  }, 300);
}

export function onAssessEvent(type, d) {
  if (type === "assess.progress" && d) {
    const epics = { ...state.assess.epics, [d.epic]: { done: d.done, total: d.total, state: d.state } };
    // Re-sync the detail pane only when the open epic (or the open ticket's epic) went busy or idle.
    const wasBusy = ACTIVE.has(state.assess.epics[d.epic]?.state);
    const relevant = d.epic === state.epicKey || d.epic === openParentKey() || (d.epic === "_noepic" && state.view === "noepic");
    setAssess(Object.values(epics).some((p) => ACTIVE.has(p.state)), epics, relevant && wasBusy !== ACTIVE.has(d.state));
    if (d.state === "failed" && d.message) toast((d.epic === "_noepic" ? "No epic" : d.epic) + ": assessment failed. " + d.message, true);
  } else if (type === "assessment.saved" || type === "epic.summary") {
    refreshSoon(d && d.epic_key === "_noepic");
  }
}

async function post(body) {
  try {
    toast("");
    await api.post("/api/assess", body);
  } catch (e) {
    if (e.code !== "jira_auth") toast(e.message, true);
  }
}

export function initAssess() {
  hooks.assessIssue = (key) => post({ issue: key });
  hooks.assessEpic = (epic, onlyMissingOrStale) =>
    post(onlyMissingOrStale ? { epic, only_missing_or_stale: true } : { epic });
  hooks.assessAll = () => {
    const n = state.epics.filter((e) => e.Epic.Key !== "_orphans").length;
    if (!n) return;
    if (window.confirm("Assess " + n + " epics? Only tickets that were never assessed or changed since are sent to Claude.")) post({});
  };
  hooks.cancelAssess = async () => {
    try {
      await api.post("/api/assess/cancel");
    } catch (e) {
      toast(e.message, true);
    }
  };
}
