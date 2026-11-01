import { api } from "./api.js";
import { el, clear } from "./dom.js";
import { state, set } from "./state.js";

const pane = () => document.getElementById("tickets-pane");
let seq = 0;

export async function loadTickets() {
  if (!state.epicKey) {
    state.groups = [];
    renderTickets();
    return;
  }
  const my = ++seq;
  const q = "group=" + encodeURIComponent(state.groupBy) + (state.weakOnly ? "&weak=1" : "");
  const g = (await api.get("/api/epics/" + encodeURIComponent(state.epicKey) + "/tickets?" + q)) || [];
  if (my !== seq) return; // a newer request superseded this one
  state.groups = g;
  renderTickets();
}

export function flagChips(row) {
  const chips = [];
  const a = row.Assessment;
  for (const f of row.Flags || []) {
    chips.push({ no_size: "no size", no_priority: "no priority", empty_description: "empty" }[f] || f);
  }
  if (a && a.Missing) {
    for (const m of a.Missing) {
      const t = { acceptance_criteria: "no AC", context: "no context", clear_ask: "unclear ask" }[m] || m;
      if (!chips.includes(t)) chips.push(t);
    }
  }
  return chips;
}

function rowNode(r) {
  const isDraft = r.DraftID !== 0 && r.DraftID != null;
  const li = el("li", { class: "row" + (isDraft ? " draft" : "") + (isDraft ? (r.DraftID === state.draftId ? " selected" : "") : r.Issue.Key === state.ticketKey ? " selected" : "") });
  li.dataset.key = r.Issue.Key;
  if (isDraft) li.append(el("span", { class: "pill draft-pill", text: "DRAFT" }));
  if (r.Issue.Priority) li.append(el("span", { class: "pill prio", text: r.Issue.Priority }));
  li.append(el("span", { class: "pill size", text: r.Issue.Size || "–" }));
  if (!isDraft) li.append(el("span", { class: "key", text: r.Issue.Key }));
  li.append(el("span", { class: "summary", text: r.Issue.Summary }));
  const chips = flagChips(r);
  for (const c of chips) li.append(el("span", { class: "chip", text: c }));
  if (!chips.length && r.Assessment && r.Assessment.Verdict === "ready") {
    li.append(el("span", { class: "chip ok", text: "✓" }));
  }
  if (r.Stale) li.append(el("span", { class: "chip stale", text: "changed since" }));
  if (isDraft) li.addEventListener("click", () => set({ draftId: r.DraftID, ticketKey: null }));
  else li.addEventListener("click", () => set({ ticketKey: r.Issue.Key, draftId: null }));
  return li;
}

export function renderTickets() {
  const p = clear(pane());
  if (!state.epicKey) {
    p.append(el("div", { class: "muted pad", text: "Select an epic." }));
    return;
  }
  const group = el("select", { attrs: { "aria-label": "Group by" } }, [
    el("option", { text: "Priority", attrs: { value: "priority" } }),
    el("option", { text: "Size", attrs: { value: "size" } }),
  ]);
  group.value = state.groupBy;
  group.addEventListener("change", () => set({ groupBy: group.value }));
  const weak = el("input", { attrs: { type: "checkbox" } });
  weak.checked = state.weakOnly;
  weak.addEventListener("change", () => set({ weakOnly: weak.checked }));
  p.append(
    el("div", { class: "pane-head" }, [
      el("strong", { text: state.epicKey === "_orphans" ? "Orphaned drafts" : state.epicKey }),
      el("label", {}, [document.createTextNode(" Group: "), group]),
      el("label", {}, [weak, document.createTextNode(" weak only")]),
    ]),
  );
  const body = el("div", { class: "scroll", attrs: { id: "ticket-scroll" } });
  for (const g of state.groups) {
    if (!g.Rows || !g.Rows.length) continue;
    body.append(el("h4", { class: "group", text: g.Name }));
    const ul = el("ul", { class: "list" });
    for (const r of g.Rows) ul.append(rowNode(r));
    body.append(ul);
  }
  if (!body.children.length) body.append(el("div", { class: "muted pad", text: "No tickets." }));
  p.append(body);
}

export function moveSelection(delta) {
  const keys = [];
  for (const g of state.groups) for (const r of g.Rows || []) if (!r.DraftID) keys.push(r.Issue.Key);
  if (!keys.length) return;
  const i = keys.indexOf(state.ticketKey);
  const n = i < 0 ? (delta > 0 ? 0 : keys.length - 1) : Math.min(keys.length - 1, Math.max(0, i + delta));
  set({ ticketKey: keys[n], draftId: null });
  const node = pane().querySelector('li[data-key="' + CSS.escape(keys[n]) + '"]');
  if (node) node.scrollIntoView({ block: "nearest" });
}
