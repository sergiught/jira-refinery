import { api } from "./api.js";
import { el, clear, icon } from "./dom.js";
import { state, set, hooks } from "./state.js";
import { PRIS, priorityPill, sizePill } from "./epics.js";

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
  if (hooks.onData) hooks.onData();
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

export function initials(name) {
  const parts = String(name || "").trim().split(/\s+/).filter(Boolean);
  if (!parts.length) return "?";
  const first = Array.from(parts[0])[0];
  const last = parts.length > 1 ? Array.from(parts[parts.length - 1])[0] : "";
  return (first + last).toUpperCase();
}

const TYPE_ICONS = ["story", "bug", "task", "epic"];

export function typeIcon(issueType, extra) {
  const slug = String(issueType || "").toLowerCase();
  return icon(TYPE_ICONS.includes(slug) ? slug : "task", "ty" + (extra ? " " + extra : ""), issueType || "Task");
}

function rowNode(r) {
  const isDraft = r.DraftID !== 0 && r.DraftID != null;
  const sel = isDraft ? r.DraftID === state.draftId : r.Issue.Key === state.ticketKey;
  const b = el("button", { class: "trow" + (isDraft ? " trow--draft" : "") + (sel ? " trow--sel" : ""), attrs: { type: "button" } });
  if (sel) b.setAttribute("aria-current", "true");
  if (!isDraft) b.dataset.key = r.Issue.Key;
  // The group header already says one of priority/size, so the pill shows the other.
  const pill = state.groupBy === "priority" ? sizePill(r.Issue.Size) : r.Issue.Priority ? priorityPill(r.Issue.Priority) : null;
  const l1 = el("span", { class: "trow__l1" });
  const lead = el("span", { class: "trow__lead" });
  if (isDraft) lead.append(el("span", { class: "chip chip--draft" }, [icon("pencil"), document.createTextNode("DRAFT")]));
  else lead.append(typeIcon(r.Issue.IssueType), el("span", { class: "key trow__k", text: r.Issue.Key }));
  l1.append(lead, el("span", { class: "trow__sum", text: r.Issue.Summary }));
  const v = r.Assessment && r.Assessment.Verdict;
  if (v === "ready" || v === "not_ready") {
    const label = (v === "ready" ? "ready" : "not ready") + (r.Stale ? " (stale)" : "");
    const vi = icon(v === "ready" ? "check-circle" : "x-circle", "trow__v trow__v--" + (v === "ready" ? "ok" : "bad") + (r.Stale ? " trow__v--stale" : ""), label);
    vi.title = label;
    l1.append(vi);
  }
  if (r.Issue.Assignee) l1.append(el("span", { class: "avatar trow__who", text: initials(r.Issue.Assignee), attrs: { role: "img", "aria-label": "Assigned to " + r.Issue.Assignee, title: r.Issue.Assignee } }));
  if (pill) l1.append(pill);
  b.append(l1);
  // Line 2 lists only problems; the verdict sits on line 1.
  const l2 = el("span", { class: "trow__l2" });
  for (const c of flagChips(r)) l2.append(el("span", { class: "chip chip--flag" }, [icon("alert-circle"), document.createTextNode(c)]));
  if (r.Stale) l2.append(el("span", { class: "chip chip--stale" }, [icon("clock"), document.createTextNode("stale")]));
  if (l2.children.length) b.append(l2);
  if (isDraft) b.addEventListener("click", () => set({ draftId: r.DraftID, ticketKey: null }));
  else b.addEventListener("click", () => set({ ticketKey: r.Issue.Key, draftId: null }));
  return b;
}

function groupIcon(name) {
  const slug = name.toLowerCase();
  return PRIS.includes(slug) ? icon("pri-" + slug) : icon(name.startsWith("No ") ? "circle" : "task");
}

export function empty(ic, title, text) {
  return el("div", { class: "empty" }, [
    el("div", { class: "empty__ic" }, [icon(ic)]),
    el("h3", { text: title }),
    text ? el("p", { text }) : null,
  ]);
}

// newTicketMenu is the "New ticket" button: a blank draft, or a chat prompt for Claude to draft one.
function newTicketMenu(epicKey) {
  const wrap = el("span", { class: "newt" });
  const btn = el("button", { class: "btn btn--sm", attrs: { type: "button", "aria-haspopup": "menu", "aria-expanded": "false" } }, [icon("plus"), document.createTextNode("New ticket"), icon("chev-down", "ic--sm")]);
  const menu = el("div", { class: "newt__menu", attrs: { role: "menu", "aria-label": "New ticket in " + epicKey } });
  menu.hidden = true;
  const item = (ic, label, hint, fn) => {
    const b = el("button", { class: "newt__item", attrs: { type: "button", role: "menuitem" } }, [icon(ic), el("span", {}, [el("b", { text: label }), el("span", { text: hint })])]);
    b.addEventListener("click", () => {
      close();
      fn();
    });
    return b;
  };
  menu.append(
    item("pencil", "Blank draft", "Write it yourself, then push to JIRA.", () => set({ ticketKey: null, draftId: "new" })),
    item("sparkle", "Ask Claude to draft\u2026", "Describe it in the chat; Claude writes the draft.", () => {
      set({ ticketKey: null, draftId: null });
      if (hooks.draftWithClaude) hooks.draftWithClaude(epicKey);
    }),
  );
  const onDoc = (e) => {
    if (!wrap.contains(e.target)) close();
  };
  const onKey = (e) => {
    if (e.key === "Escape") {
      close();
      btn.focus();
    }
  };
  function close() {
    menu.hidden = true;
    btn.setAttribute("aria-expanded", "false");
    document.removeEventListener("click", onDoc, true);
    document.removeEventListener("keydown", onKey);
  }
  btn.addEventListener("click", () => {
    if (!menu.hidden) return close();
    menu.hidden = false;
    btn.setAttribute("aria-expanded", "true");
    document.addEventListener("click", onDoc, true);
    document.addEventListener("keydown", onKey);
    menu.querySelector("button").focus();
  });
  wrap.append(btn, menu);
  return wrap;
}

export function renderTickets() {
  const p = clear(pane());
  const head = el("div", { class: "col__head" }, [el("span", { class: "col__title", text: "Tickets" })]);
  if (!state.epicKey) {
    p.append(head, empty("epic", "No epic selected", "Pick an epic to see its tickets, or use \u2191 \u2193 in the list."));
    return;
  }
  const total = state.groups.reduce((n, g) => n + (g.Rows ? g.Rows.length : 0), 0);
  head.append(
    el("span", { class: "key key--accent", text: state.epicKey === "_orphans" ? "Orphaned drafts" : state.epicKey }),
    el("span", { class: "col__count", text: String(total) }),
    el("span", { class: "col__sp" }),
    state.epicKey === "_orphans" ? null : newTicketMenu(state.epicKey),
    el("span", { class: "kbd", text: "\u2191", attrs: { "aria-hidden": "true" } }),
    el("span", { class: "kbd", text: "\u2193", attrs: { "aria-hidden": "true" } }),
  );
  const seg = el("span", { class: "seg2__g", attrs: { role: "group", "aria-label": "Group by" } });
  for (const [v, label] of [["priority", "Priority"], ["size", "Size"]]) {
    const btn = el("button", { text: label, attrs: { type: "button", "aria-pressed": String(state.groupBy === v) } });
    btn.addEventListener("click", () => set({ groupBy: v }));
    seg.append(btn);
  }
  const weak = el("input", { attrs: { type: "checkbox" } });
  weak.checked = state.weakOnly;
  weak.addEventListener("change", () => set({ weakOnly: weak.checked }));
  const tools = el("div", { class: "tools" }, [
    el("div", { class: "seg2" }, [document.createTextNode("Group by"), seg]),
    el("span", { class: "col__sp" }),
    el("label", { class: "toggle" }, [weak, document.createTextNode("Weak only")]),
  ]);
  p.append(head, tools);
  const body = el("div", { class: "col__body", attrs: { id: "ticket-scroll" } });
  for (const g of state.groups) {
    if (!g.Rows || !g.Rows.length) continue;
    const grp = el("div", { class: "grp" }, [groupIcon(g.Name), document.createTextNode(g.Name), el("span", { class: "grp__n", text: String(g.Rows.length) })]);
    const bad = g.Rows.filter((r) => r.Assessment && r.Assessment.Verdict === "not_ready").length;
    if (bad) grp.append(el("span", { class: "grp__bad", text: bad + " not ready" }));
    body.append(grp);
    const list = el("div", { class: "col__list" });
    for (const r of g.Rows) list.append(rowNode(r));
    body.append(list);
  }
  if (!body.children.length) body.append(empty("file", "No tickets", state.weakOnly ? "Nothing is weak in this epic." : ""));
  p.append(body);
}

export function moveSelection(delta) {
  const keys = [];
  for (const g of state.groups) for (const r of g.Rows || []) if (!r.DraftID) keys.push(r.Issue.Key);
  if (!keys.length) return;
  const i = keys.indexOf(state.ticketKey);
  const n = i < 0 ? (delta > 0 ? 0 : keys.length - 1) : Math.min(keys.length - 1, Math.max(0, i + delta));
  set({ ticketKey: keys[n], draftId: null });
  const node = pane().querySelector('.trow[data-key="' + CSS.escape(keys[n]) + '"]');
  if (node) node.scrollIntoView({ block: "nearest" });
}
