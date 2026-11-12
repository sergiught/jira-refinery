import { api, events } from "./api.js";
import { state, set, subscribe, hooks, lsGet } from "./state.js";
import { loadEpics, renderEpics } from "./epics.js";
import { loadAttention, renderAttention } from "./attention.js";
import { loadNoEpic, noEpicRequested, renderNoEpic, renderViewSwitch } from "./noepic.js";
import { loadTickets, renderTickets, moveSelection } from "./tickets.js";
import { renderDetail, onDetailEvent, resetStandup, refreshDetailStats } from "./detail.js";
import { initAssess, onAssessEvent, loadAssessStatus } from "./assess.js";
import { initFolders, setHome, loadFolders } from "./folders.js";
import { loadSuggestions, loadSuggestStatus, onSuggestEvent } from "./suggest.js";
import { initChat, onChatEvent, resetRunning } from "./chat.js";

const $ = (id) => document.getElementById(id);

function showError(msg) {
  $("error-msg").textContent = msg || "";
  $("error-banner").hidden = !msg;
}

async function guarded(fn) {
  try {
    showError("");
    await fn();
  } catch (e) {
    if (e.code !== "jira_auth") showError(e.message);
  }
}

async function loadInfo() {
  const info = await api.get("/api/info");
  setHome(info.home);
  const sel = $("board-picker");
  sel.replaceChildren();
  for (const b of info.boards || []) {
    const o = document.createElement("option");
    o.value = String(b.ID);
    o.textContent = b.Name;
    sel.append(o);
  }
  const cur = info.board && typeof info.board === "object" ? info.board.ID : info.board;
  if (cur != null) sel.value = String(cur);
}

// applyDivider sets the detail/chat split; a no-op while the chat is collapsed to its strip.
export function applyDivider(r = state.dividerRatio) {
  if (!$("right-pane").classList.contains("right--chat-open")) return;
  $("detail-pane").style.flex = r + " 1 0";
  $("claude-pane").style.flex = 1 - r + " 1 0";
}

function setupDivider() {
  const right = $("right-pane");
  const apply = applyDivider;
  apply(state.dividerRatio);
  const div = $("divider");
  div.addEventListener("pointerdown", (e) => {
    div.setPointerCapture(e.pointerId);
    let dragRatio = state.dividerRatio;
    const move = (ev) => {
      const r = right.getBoundingClientRect();
      const ratio = Math.min(0.9, Math.max(0.1, (ev.clientY - r.top) / r.height));
      dragRatio = ratio;
      apply(ratio);
    };
    const end = () => {
      div.removeEventListener("pointermove", move);
      div.removeEventListener("pointerup", end);
      div.removeEventListener("pointercancel", end);
      div.removeEventListener("lostpointercapture", end);
      set({ dividerRatio: dragRatio }); // persist once, on drag end
    };
    div.addEventListener("pointermove", move);
    div.addEventListener("pointerup", end);
    div.addEventListener("pointercancel", end);
    div.addEventListener("lostpointercapture", end);
  });
  div.addEventListener("keydown", (e) => {
    if (e.key !== "ArrowUp" && e.key !== "ArrowDown") return;
    e.preventDefault();
    e.stopPropagation(); // keep the list-selection shortcuts out of it
    const r = Math.min(0.9, Math.max(0.1, state.dividerRatio + (e.key === "ArrowUp" ? -0.05 : 0.05)));
    apply(r);
    set({ dividerRatio: r });
  });
}

function setupKeys() {
  document.addEventListener("keydown", (e) => {
    const t = e.target;
    if (e.key === "/" && !e.metaKey && !e.ctrlKey && !e.altKey && !(t && /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t && t.isContentEditable)) {
      const s = document.getElementById("ticket-search");
      if (s && !document.querySelector("dialog[open]")) {
        e.preventDefault();
        s.focus();
      }
      return;
    }
    if (t && /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
    if (document.querySelector("dialog[open]")) return; // keys inside a dialog must not move or clear the selection behind it
    if (e.key === "ArrowDown") {
      e.preventDefault();
      moveSelection(1);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      moveSelection(-1);
    } else if (e.key === "Escape") {
      set({ ticketKey: null, draftId: null });
    }
  });
}

subscribe((changed) => {
  if (changed.includes("epicKey") || changed.includes("groupBy")) {
    guarded(loadTickets);
  }
  if (changed.includes("view")) {
    renderViewSwitch();
    if (state.view === "epics") autoSelectEpic();
    if (state.view === "noepic") {
      renderEpics();
      renderNoEpic();
    } else if (state.view === "attention") {
      renderEpics();
      renderAttention();
    } else {
      renderEpics();
      renderTickets();
    }
    guarded(renderDetail);
  } else if (changed.includes("neSort") && state.view === "noepic") {
    renderNoEpic();
  }
  if (changed.includes("epicKey")) renderEpics();
  if (changed.includes("ticketKey") || changed.includes("draftId")) {
    renderTickets();
    if (state.view === "noepic") renderNoEpic();
    if (state.view === "attention") renderAttention();
    guarded(renderDetail);
  } else if (changed.includes("epicKey")) {
    guarded(renderDetail);
  }
  if (hooks.onSelection && (changed.includes("epicKey") || changed.includes("ticketKey") || changed.includes("view"))) {
    hooks.onSelection({ epicKey: state.epicKey, ticketKey: state.ticketKey });
  }
});

// autoSelectEpic picks the stored epic (if still on the board) or the first real one when the epics view has none.
function autoSelectEpic() {
  if (state.view !== "epics" || state.epicKey) return;
  const real = state.epics.filter((e) => e.Epic.Key !== "_orphans");
  if (real.length) set({ epicKey: real.some((e) => e.Epic.Key === lsGet("epicKey")) ? lsGet("epicKey") : real[0].Epic.Key });
}

// clearStaleTicket drops a selected ticket that no loaded epic, no-epic or attention row contains (e.g. after a board switch).
function clearStaleTicket() {
  const k = state.ticketKey;
  if (!k) return;
  const has = (rows) => (rows || []).some((r) => r.Issue && r.Issue.Key === k);
  if (state.groups.some((g) => has(g.Rows)) || has(state.noEpic.rows) || state.attention.some((a) => a.Row.Issue.Key === k)) return;
  set({ ticketKey: null });
}

async function reload() {
  await loadInfo();
  loadFolders();
  await loadEpics();
  autoSelectEpic();
  await loadTickets();
  await Promise.all([
    loadNoEpic().catch((e) => console.warn("no-epic load failed:", e.message)),
    loadAttention().catch((e) => console.warn("attention load failed:", e.message)),
  ]);
  clearStaleTicket();
  loadSuggestions().catch((e) => console.warn("suggestions load failed:", e.message));
  if (state.draftId || document.querySelector("dialog[open]")) return; // never rebuild an open draft editor or under a dialog
  // Keep the reader's place across the re-render, but only if the same ticket/epic is still selected.
  const pane = document.getElementById("detail-pane");
  const top = pane.scrollTop;
  const key = state.ticketKey || state.epicKey;
  await renderDetail();
  if ((state.ticketKey || state.epicKey) === key) pane.scrollTop = top;
}

// refreshNow reloads from JIRA quietly: no toast, no error banner; the board.loaded event re-renders.
let refreshing = false;
let lastRefresh = Date.now();
export async function refreshNow() {
  if (refreshing) return;
  refreshing = true;
  lastRefresh = Date.now();
  try {
    await api.post("/api/refresh");
  } catch (e) {
    console.warn("auto-refresh failed:", e.message);
  } finally {
    refreshing = false;
  }
}
window.refreshNow = refreshNow;
setInterval(() => {
  if (document.visibilityState === "visible") refreshNow();
}, 5 * 60 * 1000);
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible" && Date.now() - lastRefresh > 5 * 60 * 1000) refreshNow();
});

// setLoaderText swaps the text after the spinner in the startup loader; no-op once it is gone.
function setLoaderText(text) {
  const m = $("loader-msg");
  if (m) m.lastChild.textContent = text;
}

function stageText(d) {
  if (d.stage === "epics") return "Loading epics…";
  if (d.stage === "children") return "Loading tickets (" + d.count + " epics)…";
  if (d.stage === "timings") return "Loading timings…";
  return "";
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// waitForBoard holds the startup loader while the server is still fetching the board from JIRA,
// for at most 30s; after that the shell shows and board.loaded re-renders it when the fetch lands.
async function waitForBoard() {
  const until = Date.now() + 30_000;
  try {
    while (Date.now() < until && (await api.get("/api/loading")).loading) await sleep(400);
  } catch (e) {
    console.warn("loading check failed:", e.message); // reload surfaces the real error
  }
}

// hideLoader removes the startup loader, fading it only if it had become visible.
function hideLoader() {
  $("app").inert = false;
  const l = $("loader");
  if (!l) return;
  if (getComputedStyle(l).opacity === "0") return l.remove();
  l.classList.add("loader--done");
  l.addEventListener("animationend", () => l.remove(), { once: true });
}

async function main() {
  $("board-picker").addEventListener("change", (e) => guarded(() => api.post("/api/board", { id: Number(e.target.value) })));
  $("error-dismiss").addEventListener("click", () => showError(""));
  $("refresh").addEventListener("click", () => guarded(() => api.post("/api/refresh")));
  setupDivider();
  setupKeys();
  renderViewSwitch();
  if (state.view === "noepic") renderNoEpic();
  else if (state.view === "attention") {
    renderEpics();
    renderAttention();
  } else {
    renderEpics();
    renderTickets();
  }
  initAssess();
  initFolders();
  initChat();
  events(
    (type, data) => {
      if (type === "board.loaded") reload().catch((e) => console.warn("reload failed:", e.message));
      if (type.startsWith("draft.")) {
        guarded(loadTickets);
        loadNoEpic().catch(() => {});
        if (type === "draft.pushed") loadAttention().catch(() => {});
      }
      if (type === "edit.pushed" || (type === "assess.progress" && data.state === "done")) loadAttention().catch(() => {});
      if (type === "load.progress" && data.state === "start" && stageText(data)) setLoaderText(stageText(data));
      if (type === "noepic.changed") {
        loadNoEpic().catch(() => {});
        loadAttention().catch(() => {});
        loadEpics().catch(() => {});
      }
      if (type === "done.changed") refreshDetailStats();
      if (type === "done.changed") refreshDetailStats();
      onDetailEvent(type, data);
      onAssessEvent(type, data);
      onSuggestEvent(type, data);
      onChatEvent(type, data);
      hooks.onEvent(type, data);
    },
    () => {
      resetRunning();
      resetStandup();
      loadAssessStatus().catch(() => {});
      loadSuggestStatus().catch(() => {});
      if (noEpicRequested()) loadNoEpic().catch(() => {}); // a noepic.changed lost while SSE was down must not strand the card
      refreshDetailStats(); // a done.changed lost while SSE was down must not strand the loading label
    },
  );
  await waitForBoard();
  await guarded(reload);
}

main().finally(hideLoader); // a throw anywhere in startup must not leave the loader covering the app
