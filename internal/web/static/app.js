import { api, events, onAuthError } from "./api.js";
import { state, set, subscribe, hooks } from "./state.js";
import { loadEpics, renderEpics } from "./epics.js";
import { loadTickets, renderTickets, moveSelection } from "./tickets.js";
import { renderDetail } from "./detail.js";

const $ = (id) => document.getElementById(id);

function showError(msg) {
  const b = $("error-banner");
  b.textContent = msg || "";
  b.hidden = !msg;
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
  const parts = String(info.folder || "").split("/").filter(Boolean);
  $("folder").textContent = "project: " + (parts[parts.length - 1] || "");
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

function setupDivider() {
  const right = $("right-pane");
  const apply = () => {
    right.style.gridTemplateRows = state.dividerRatio + "fr 6px " + (1 - state.dividerRatio) + "fr";
  };
  apply();
  const div = $("divider");
  div.addEventListener("pointerdown", (e) => {
    div.setPointerCapture(e.pointerId);
    const move = (ev) => {
      const r = right.getBoundingClientRect();
      const ratio = Math.min(0.9, Math.max(0.1, (ev.clientY - r.top) / r.height));
      state.dividerRatio = ratio;
      apply();
    };
    const up = () => {
      div.removeEventListener("pointermove", move);
      div.removeEventListener("pointerup", up);
      set({ dividerRatio: state.dividerRatio + 1e-9 }); // persist (forces change)
    };
    div.addEventListener("pointermove", move);
    div.addEventListener("pointerup", up);
  });
}

function setupKeys() {
  document.addEventListener("keydown", (e) => {
    const t = e.target;
    if (t && /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      moveSelection(1);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      moveSelection(-1);
    } else if (e.key === "Enter") {
      if (state.ticketKey) renderDetail();
    } else if (e.key === "Escape") {
      set({ ticketKey: null });
    }
  });
}

subscribe((changed) => {
  if (changed.includes("epicKey") || changed.includes("groupBy") || changed.includes("weakOnly")) {
    guarded(loadTickets);
  }
  if (changed.includes("epicKey")) renderEpics();
  if (changed.includes("ticketKey")) {
    renderTickets();
    guarded(renderDetail);
  } else if (changed.includes("epicKey")) {
    guarded(renderDetail);
  }
  if (hooks.onSelection && (changed.includes("epicKey") || changed.includes("ticketKey"))) {
    hooks.onSelection({ epicKey: state.epicKey, ticketKey: state.ticketKey });
  }
});

async function reload() {
  await loadInfo();
  await loadEpics();
  await loadTickets();
  await renderDetail();
}

async function main() {
  onAuthError(() => ($("auth-banner").hidden = false));
  $("board-picker").addEventListener("change", (e) => guarded(() => api.post("/api/board", { id: Number(e.target.value) })));
  $("refresh").addEventListener("click", () => guarded(() => api.post("/api/refresh")));
  setupDivider();
  setupKeys();
  renderEpics();
  renderTickets();
  events((type) => {
    if (type === "board.loaded") guarded(reload);
    if (type === "jira.auth_error") $("auth-banner").hidden = false;
    if (hooks.onEvent) hooks.onEvent(type);
  });
  await guarded(reload);
}

main();
