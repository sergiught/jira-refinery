import { api } from "./api.js";
import { el, clear, icon } from "./dom.js";
import { state, set, hooks } from "./state.js";
import { PRIS, priorityPill, sizePill } from "./epics.js";

const pane = () => document.getElementById("tickets-pane");
let seq = 0;
let epicStats = null; // stats of state.epicKey for the summary above the list; null while unknown

export async function loadTickets() {
  if (!state.epicKey) {
    state.groups = [];
    epicStats = null;
    renderTickets();
    return;
  }
  const my = ++seq;
  const key = state.epicKey;
  const q = "group=" + encodeURIComponent(state.groupBy) + (state.weakOnly ? "&weak=1" : "");
  // Stats are best-effort: a failure only hides the numbers, never the list.
  const statsReq = key === "_orphans" ? Promise.resolve(null) : api.get("/api/epics/" + encodeURIComponent(key) + "/stats").catch((e) => (console.warn("epic stats failed:", e.message), null));
  const [g, st] = await Promise.all([api.get("/api/epics/" + encodeURIComponent(key) + "/tickets?" + q), statsReq]);
  if (my !== seq) return; // a newer request superseded this one
  state.groups = g || [];
  epicStats = st;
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
  // The group header already says one of priority/size, so the pill shows the other; ungrouped rows show both.
  const pill = state.groupBy === "priority" ? sizePill(r.Issue.Size) : r.Issue.Priority ? priorityPill(r.Issue.Priority) : null;
  const pill2 = state.groupBy === "none" ? sizePill(r.Issue.Size) : null;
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
  if (pill && pill2) l1.append(el("span", { class: "trow__pills" }, [pill, pill2]));
  else if (pill || pill2) l1.append(pill || pill2);
  b.append(l1);
  // Line 2 lists only problems; the verdict sits on line 1.
  const l2 = el("span", { class: "trow__l2" });
  for (const c of flagChips(r)) l2.append(el("span", { class: "chip chip--flag" }, [icon("alert-circle"), document.createTextNode(c)]));
  if (r.Stale) l2.append(el("span", { class: "chip chip--stale" }, [icon("clock"), document.createTextNode("stale")]));
  if (!isDraft) {
    if (state.groupBy !== "status" && r.Issue.Status) l2.append(el("span", { class: "chip chip--flag", text: r.Issue.Status }));
    if (r.Issue.StatusCategory === "indeterminate" && r.StatusSince) {
      l2.append(el("span", { class: "chip " + (r.Stuck ? "chip--bad" : "chip--flag"), text: r.DaysInStatus + "d in " + r.Issue.Status, attrs: { title: "In " + r.Issue.Status + " for " + r.DaysInStatus + " working days (limit 5)" } }));
    }
    const blockers = r.Issue.BlockedBy || [];
    if (blockers.length) {
      l2.append(el("span", { class: "chip chip--bad", attrs: { title: "Blocked by " + blockers.join(", ") } }, [icon("alert-circle"), document.createTextNode("Blocked")]));
    }
  }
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

function filteredGroups() {
  const q = state.search.trim().toLowerCase();
  if (!q) return state.groups;
  const hit = (r) => [r.Issue && r.Issue.Key, r.Issue && r.Issue.Summary, r.Issue && r.Issue.Assignee].some((v) => String(v || "").toLowerCase().includes(q));
  return state.groups.map((g) => ({ ...g, Rows: (g.Rows || []).filter(hit) }));
}

export function statBar(label, c, unit) {
  const total = c.New + c.InProgress + c.Done;
  const bar = el("div", { class: "sbar__bar", attrs: { role: "img", "aria-label": c.New + " to do, " + c.InProgress + " in progress, " + c.Done + " done" + unit } });
  for (const [cls, n] of [["new", c.New], ["prog", c.InProgress], ["done", c.Done]]) {
    if (!n) continue;
    const seg = el("span", { class: "sbar__seg sbar__seg--" + cls });
    seg.style.width = (n * 100) / total + "%";
    bar.append(seg);
  }
  const legend = el("span", { class: "sbar__legend", text: c.New + " to do \u00b7 " + c.InProgress + " in progress \u00b7 " + c.Done + " done" });
  return el("div", { class: "sbar" }, [el("span", { class: "sbar__l", text: label }), bar, legend]);
}

// summaryNode is the epic's health and stats, shown above the ticket list; collapsed it is one line.
function summaryNode() {
  const ev = state.epics.find((e) => e.Epic.Key === state.epicKey);
  if (!ev || state.epicKey === "_orphans") return null;
  const h = ev.Health || {};
  const total = h.Total || 0;
  const ready = Math.max(0, (h.Assessed || 0) - (h.NotReady || 0));
  const bad = h.NotReady || 0;
  const none = Math.max(0, total - (h.Assessed || 0));
  const s = epicStats;
  const stuck = s && s.Stuck ? s.Stuck.length : 0;
  const blocked = s && s.Blocked ? s.Blocked.length : 0;
  const own = ev.Assessment && ev.Assessment.Verdict;
  const brief = [ready + "/" + total + " ready"];
  if (own === "not_ready") brief.unshift("epic needs work");
  if (bad) brief.push(bad + " not ready");
  if (stuck) brief.push(stuck + " stuck");
  if (blocked) brief.push(blocked + " blocked");
  const toggle = el("button", { class: "tsum__head", attrs: { type: "button", "aria-expanded": String(state.summaryOpen) } }, [
    icon(state.summaryOpen ? "chev-down" : "chev-right", "ic--sm"),
    el("span", { class: "tsum__t", text: "Epic health" }),
    el("span", { class: "tsum__brief" + (stuck || bad || own === "not_ready" ? " tsum__brief--bad" : ""), text: brief.join(" \u00b7 ") }),
  ]);
  toggle.addEventListener("click", () => {
    set({ summaryOpen: !state.summaryOpen });
    renderTickets();
  });
  const box = el("div", { class: "tsum" }, [toggle]);
  if (!state.summaryOpen) return box;
  const hbar = el("div", { class: "hov__bar", attrs: { role: "img", "aria-label": ready + " ready, " + bad + " not ready, " + none + " not assessed" } });
  for (const [cls, n] of [["s-ok", ready], ["s-bad", bad], ["s-none", none]]) {
    if (!n) continue;
    const seg = el("i", { class: cls });
    seg.style.flex = String(n);
    hbar.append(seg);
  }
  const assessed = el("div", { class: "sbar" }, [
    el("span", { class: "sbar__l", text: "Assessed" }),
    hbar,
    el("span", { class: "sbar__legend", text: ready + " ready \u00b7 " + bad + " not ready \u00b7 " + none + " not assessed" + (h.Stale ? " \u00b7 changed since assessed" : "") }),
  ]);
  const ownText = own === "not_ready" ? "Epic description needs work" : own === "ready" ? "Epic description is ready" : "Epic description not assessed";
  const ownLine = el("p", { class: "tsum__own" + (own === "not_ready" ? " tsum__own--bad" : "") }, [
    icon(own === "not_ready" ? "x-circle" : own === "ready" ? "check-circle" : "circle", "ic--sm"),
    document.createTextNode(ownText + (own && ev.Stale ? " (changed since)" : "")),
  ]);
  if (own === "not_ready" && ev.Assessment.Reason) ownLine.title = ev.Assessment.Reason;
  const body = el("div", { class: "tsum__body" }, [ownLine, assessed]);
  if (s && s.Counts) {
    body.append(statBar("Tickets", s.Counts, ""), statBar("Points", s.Points, " points"));
    const facts = [];
    if (stuck) facts.push(stuck + " stuck > 5d");
    if (blocked) facts.push(blocked + " blocked");
    if (s.Unsized) facts.push(s.Unsized + " unsized");
    if (s.CycleAvgDays != null) facts.push("avg cycle " + s.CycleAvgDays.toFixed(1) + "d");
    if (s.OldestOpen) facts.push("oldest open " + s.OldestOpen.Days + "d");
    if (facts.length) body.append(el("p", { class: "tsum__facts", text: facts.join(" \u00b7 ") }));
  }
  box.append(body);
  return box;
}

// Fills (or refills) the scroll body in place so the search input keeps focus and the list keeps its scroll position.
function fillBody(body) {
  clear(body);
  const sum = summaryNode();
  if (sum) body.append(sum);
  for (const g of filteredGroups()) {
    if (!g.Rows || !g.Rows.length) continue;
    const grp = el("div", { class: "grp" }, [groupIcon(g.Name), document.createTextNode(g.Name), el("span", { class: "grp__n", text: String(g.Rows.length) })]);
    const bad = g.Rows.filter((r) => r.Assessment && r.Assessment.Verdict === "not_ready").length;
    if (bad) grp.append(el("span", { class: "grp__bad", text: bad + " not ready" }));
    const stuck = g.Rows.filter((r) => r.Stuck).length;
    if (stuck) grp.append(el("span", { class: "grp__bad", text: stuck + " stuck" }));
    if (state.groupBy !== "none") body.append(grp);
    const list = el("div", { class: "col__list" });
    for (const r of g.Rows) list.append(rowNode(r));
    body.append(list);
  }
  if (body.children.length === (sum ? 1 : 0)) {
    if (state.search.trim()) body.append(empty("search", "No tickets match", "Nothing matches \u201c" + state.search.trim() + "\u201d."));
    else body.append(empty("file", "No tickets", state.weakOnly ? "Nothing is weak in this epic." : ""));
  }
}

export function renderTickets() {
  if (state.view === "noepic") return;
  const prev = document.getElementById("ticket-scroll");
  const prevTop = prev ? prev.scrollTop : 0;
  const hadFocus = document.activeElement && document.activeElement.id === "ticket-search";
  const p = clear(pane());
  const head = el("div", { class: "col__head" }, [el("span", { class: "col__title", text: "Tickets" })]);
  if (!state.epicKey) {
    p.append(head, empty("epic", "No epic selected", "Pick an epic to see its tickets, or use \u2191 \u2193 in the list."));
    return;
  }
  const total = state.groups.reduce((n, g) => n + (g.Rows ? g.Rows.length : 0), 0);
  const count = el("span", { class: "col__count" });
  const setCount = () => {
    const shown = filteredGroups().reduce((n, g) => n + (g.Rows ? g.Rows.length : 0), 0);
    count.textContent = state.search.trim() ? shown + " / " + total : String(total);
  };
  setCount();
  head.append(
    el("span", { class: "key key--accent", text: state.epicKey === "_orphans" ? "Orphaned drafts" : state.epicKey }),
    count,
    el("span", { class: "col__sp" }),
    state.epicKey === "_orphans" ? null : newTicketMenu(state.epicKey),
    el("span", { class: "kbd", text: "\u2191", attrs: { "aria-hidden": "true" } }),
    el("span", { class: "kbd", text: "\u2193", attrs: { "aria-hidden": "true" } }),
  );
  const seg = el("span", { class: "seg2__g", attrs: { role: "group", "aria-label": "Group by" } });
  for (const [v, label] of [["none", "None"], ["priority", "Priority"], ["size", "Size"], ["status", "Status"], ["assignee", "Assignee"]]) {
    const btn = el("button", { text: label, attrs: { type: "button", "aria-pressed": String(state.groupBy === v) } });
    btn.addEventListener("click", () => set({ groupBy: v }));
    seg.append(btn);
  }
  const weak = el("input", { attrs: { type: "checkbox" } });
  weak.checked = state.weakOnly;
  weak.addEventListener("change", () => set({ weakOnly: weak.checked }));
  const search = el("input", { class: "tsearch", attrs: { type: "search", id: "ticket-search", placeholder: "Filter tickets", "aria-label": "Filter tickets" } });
  search.value = state.search;
  const tools = el("div", { class: "tools" }, [
    el("div", { class: "seg2" }, [document.createTextNode("Group by"), seg]),
  ]);
  const searchRow = el("div", { class: "tsearch__row" }, [search, el("label", { class: "toggle" }, [weak, document.createTextNode("Weak only")])]);
  p.append(head, tools, searchRow);
  const body = el("div", { class: "col__body", attrs: { id: "ticket-scroll" } });
  fillBody(body);
  search.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !search.value) return;
    e.stopPropagation();
    search.value = "";
    search.dispatchEvent(new Event("input"));
  });
  search.addEventListener("input", () => {
    state.search = search.value;
    setCount();
    fillBody(body);
  });
  p.append(body);
  body.scrollTop = prevTop;
  if (hadFocus) search.focus();
}

export function moveSelection(delta) {
  if (state.view === "noepic") return;
  const keys = [];
  for (const g of filteredGroups()) for (const r of g.Rows || []) if (!r.DraftID) keys.push(r.Issue.Key);
  if (!keys.length) return;
  const i = keys.indexOf(state.ticketKey);
  const n = i < 0 ? (delta > 0 ? 0 : keys.length - 1) : Math.min(keys.length - 1, Math.max(0, i + delta));
  set({ ticketKey: keys[n], draftId: null });
  const node = pane().querySelector('.trow[data-key="' + CSS.escape(keys[n]) + '"]');
  if (node) node.scrollIntoView({ block: "nearest" });
}
