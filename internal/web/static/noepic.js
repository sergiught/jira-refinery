import { api } from "./api.js";
import { el, clear, icon, toast as domToast } from "./dom.js";
import { state, set } from "./state.js";
import { PRIS, priorityPill, sizePill } from "./epics.js";
import { typeIcon, flagChips, initials, empty } from "./tickets.js";
import { ACTIVE } from "./assess.js";
import { attachErrors, openEpicPicker, newEpicFromSelected } from "./attach.js";
import { renderSuggestions } from "./suggest.js";

const NOEPIC = "_noepic";
const BATCH = 20; // tickets per Claude call; the server batches the same way
const pane = () => document.getElementById("tickets-pane");
const toast = (msg, bad) => domToast(msg, "noepic", bad);
let seq = 0;
let epicTypeId = null; // from /api/meta; null until fetched
const ticketProject = (r) => r.Issue.ProjectKey || String(r.Issue.Key).slice(0, String(r.Issue.Key).lastIndexOf("-"));

export const isDraft = (r) => r.DraftID !== 0 && r.DraftID != null;

export async function loadNoEpic() {
  const my = ++seq;
  let g;
  try {
    g = await api.get("/api/noepic");
  } catch (e) {
    if (my !== seq) return;
    state.noEpic = { ...state.noEpic, loaded: true, error: e.message, loading: false, truncated: false };
    renderViewSwitch();
    if (state.view === "noepic") renderNoEpic();
    return;
  }
  if (my !== seq) return; // a newer request superseded this one
  const rows = (g && g.rows) || [];
  // Rows don't carry an epic draft's ticket count; fetch it from the draft itself (best effort).
  await Promise.all(rows.filter((r) => isDraft(r) && r.Issue.IssueType === "Epic").map((r) =>
    api.get("/api/drafts/" + r.DraftID).then((d) => (r.ticketCount = (d.TicketKeys || []).length)).catch(() => {})));
  if (my !== seq) return;
  const keys = new Set(rows.filter((r) => !isDraft(r)).map((r) => r.Issue.Key));
  for (const k of [...state.ticked]) if (!keys.has(k)) state.ticked.delete(k);
  state.noEpic = { rows, loaded: true, error: "", loading: !!g.loading, truncated: !!g.truncated };
  renderViewSwitch();
  if (state.view === "noepic") renderNoEpic();
}

// shownRows is the rows after the filter and sort; drafts always sit on top.
export function shownRows() {
  const q = state.neFilter.trim().toLowerCase();
  const rows = state.noEpic.rows.filter((r) => !q || [r.Issue.Key, r.Issue.Summary].some((v) => String(v || "").toLowerCase().includes(q)));
  const pri = (r) => {
    const i = PRIS.indexOf(String(r.Issue.Priority || "").toLowerCase());
    return i < 0 ? PRIS.length : i;
  };
  const cmp = {
    created: (a, b) => String(b.Issue.Created || "").localeCompare(String(a.Issue.Created || "")),
    priority: (a, b) => pri(a) - pri(b),
    type: (a, b) => String(a.Issue.IssueType || "").localeCompare(String(b.Issue.IssueType || "")),
  }[state.neSort];
  return rows.map((r, i) => [r, i]).sort(([a, i], [b, j]) => isDraft(b) - isDraft(a) || cmp(a, b) || i - j).map(([r]) => r);
}

export function tick(keys, on) {
  for (const k of keys) {
    if (on) {
      state.ticked.add(k);
      attachErrors.delete(k);
    } else state.ticked.delete(k);
  }
  refreshList();
}

// renderViewSwitch draws the Epics | No epic | Attention tabs in the header. The count
// rides in its own pill; a null count means the number isn't known yet.
export function renderViewSwitch() {
  const host = document.getElementById("view-switch");
  if (!host) return;
  clear(host);
  const n = state.noEpic.rows.filter((r) => !isDraft(r)).length;
  const e = state.epics.filter((x) => x.Epic.Key !== "_orphans").length;
  for (const [v, label, count] of [
    ["epics", "Epics", state.epicsLoaded ? e : null],
    ["noepic", "No epic", state.noEpic.error ? null : n],
    ["attention", "Attention", state.attentionLoaded ? state.attention.length : null],
  ]) {
    const b = el("button", { attrs: { type: "button", "aria-pressed": String(state.view === v) } }, [
      el("span", { text: label }),
      count == null ? null : el("span", { class: "tabs__n", text: String(count) }),
    ]);
    b.addEventListener("click", () => set({ view: v, ticketKey: null, draftId: null }));
    host.append(b);
  }
}

function rowNode(r) {
  const draft = isDraft(r);
  const sel = draft ? r.DraftID === state.draftId : r.Issue.Key === state.ticketKey;
  const wrap = el("div", { class: "nrow" + (draft ? " nrow--draft" : "") + (sel ? " nrow--sel" : "") });
  if (!draft) {
    const cb = el("input", { attrs: { type: "checkbox", "aria-label": "Select " + r.Issue.Key } });
    cb.checked = state.ticked.has(r.Issue.Key);
    cb.addEventListener("change", () => tick([r.Issue.Key], cb.checked));
    wrap.append(cb);
  } else {
    wrap.append(el("span", { class: "nrow__cb" }));
  }
  const b = el("button", { class: "nrow__main", attrs: { type: "button" } });
  if (sel) b.setAttribute("aria-current", "true");
  if (!draft) b.dataset.key = r.Issue.Key;
  const l1 = el("span", { class: "nrow__l1" });
  if (draft) {
    const kind = r.Issue.IssueType === "Epic" ? "EPIC DRAFT" + (r.ticketCount != null ? " \u00b7 " + r.ticketCount + " tickets" : "") : "DRAFT";
    l1.append(el("span", { class: "chip chip--draft" }, [icon("pencil"), document.createTextNode(kind)]));
  } else {
    l1.append(typeIcon(r.Issue.IssueType), el("span", { class: "key", text: r.Issue.Key }));
    if (r.HasEdit) l1.append(el("span", { class: "chip chip--edit" }, [document.createTextNode("EDIT")]));
  }
  l1.append(el("span", { class: "nrow__sum", text: r.Issue.Summary }));
  const v = r.Assessment && r.Assessment.Verdict;
  if (v === "ready" || v === "not_ready") {
    const label = (v === "ready" ? "ready" : "not ready") + (r.Stale ? " (stale)" : "");
    const vi = icon(v === "ready" ? "check-circle" : "x-circle", "trow__v--" + (v === "ready" ? "ok" : "bad") + (r.Stale ? " trow__v--stale" : ""), label);
    vi.title = label;
    l1.append(vi);
  }
  if (r.Issue.Assignee) l1.append(el("span", { class: "avatar", text: initials(r.Issue.Assignee), attrs: { role: "img", "aria-label": "Assigned to " + r.Issue.Assignee, title: r.Issue.Assignee } }));
  if (r.Issue.Priority) l1.append(priorityPill(r.Issue.Priority));
  const sz = sizePill(r.Issue.Size);
  if (sz) l1.append(sz);
  b.append(l1);
  const l2 = el("span", { class: "nrow__l2" });
  for (const c of flagChips(r)) l2.append(el("span", { class: "chip chip--flag" }, [icon("alert-circle"), document.createTextNode(c)]));
  if (r.Stale) l2.append(el("span", { class: "chip chip--stale" }, [icon("clock"), document.createTextNode("stale")]));
  if (!draft && r.Issue.StatusCategory === "done" && r.Issue.Status) l2.append(el("span", { class: "chip", text: r.Issue.Status }));
  if (l2.children.length) b.append(l2);
  if (!draft && attachErrors.has(r.Issue.Key)) b.append(el("span", { class: "nrow__err", text: attachErrors.get(r.Issue.Key) }));
  b.addEventListener("click", () => set(draft ? { draftId: r.DraftID, ticketKey: null } : { ticketKey: r.Issue.Key, draftId: null }));
  wrap.append(b);
  return wrap;
}

let ui = null; // handles into the current toolbar so ticks update it in place

export function refreshList() {
  if (!ui || !ui.body.isConnected) return;
  const rows = shownRows();
  const top = ui.body.scrollTop;
  const list = el("div", { class: "col__list" });
  for (const r of rows) list.append(rowNode(r));
  ui.body.replaceChildren(list);
  if (!rows.length && !state.noEpic.loading) {
    ui.body.append(state.neFilter.trim()
      ? empty("search", "No tickets match", "Nothing matches “" + state.neFilter.trim() + "”.")
      : state.noEpic.error
        ? empty("alert-circle", "Couldn't load tickets with no epic", state.noEpic.error + ". Try Refresh.")
        : empty("file", "No tickets without an epic", state.noEpic.loaded ? "" : "Loading…"));
  }
  ui.body.scrollTop = top;
  const n = state.ticked.size;
  ui.sel.textContent = n + " selected";
  const busy = ACTIVE.has(state.assess.epics[NOEPIC]?.state);
  ui.check.disabled = n === 0 || busy || noEpicPending();
  ui.count.textContent = String(state.noEpic.rows.filter((r) => !isDraft(r)).length);
  ui.add.disabled = n === 0;
  const projects = new Set(state.noEpic.rows.filter((r) => !isDraft(r) && state.ticked.has(r.Issue.Key)).map(ticketProject));
  const why = projects.size > 1 ? "All selected tickets must be in one project" : epicTypeId === "" ? "This project has no Epic issue type" : "";
  ui.newEpic.disabled = n === 0 || !!why || noEpicPending();
  if (why) ui.newEpic.title = why;
  else ui.newEpic.removeAttribute("title");
  ui.add.textContent = "";
  ui.add.append(icon("folder"), document.createTextNode(n ? "Add " + n + " to epic…" : "Add to epic…"));
  ui.layoutTools();
}

async function checkSelected() {
  const keys = [...state.ticked];
  if (!keys.length) return;
  if (keys.length > BATCH && !window.confirm("Assess " + keys.length + " tickets with Claude? This runs about " + Math.ceil(keys.length / BATCH) + " Claude calls.")) return;
  try {
    toast("");
    await api.post("/api/assess", { keys });
  } catch (e) {
    if (e.code !== "jira_auth") toast(e.message, true);
  }
}

async function newTicket() {
  let projects = [];
  try {
    projects = ((await api.get("/api/meta")) || {}).projects || [];
  } catch (e) {
    toast(e.message, true);
    return;
  }
  set({ draftSeed: { EpicKey: "", ProjectKey: projects[0] || "" }, ticketKey: null, draftId: "new" });
}

export const noEpicPending = () => !!(state.noEpic.loading && !state.noEpic.rows.length);
// noEpicRequested reports whether a no-epic fetch has been started at least once.
export const noEpicRequested = () => seq > 0;

export function renderNoEpic() {
  renderSuggestions();
  const hadFocus = document.activeElement && document.activeElement.id === "noepic-filter";
  const caret = hadFocus ? [document.activeElement.selectionStart, document.activeElement.selectionEnd] : null;
  const prevTop = ui && ui.body.isConnected ? ui.body.scrollTop : 0;
  const p = clear(pane());
  const count = el("span", { class: "col__count" });
  const head = el("div", { class: "col__head" }, [el("span", { class: "col__title", text: "No epic" }), count, el("span", { class: "col__sp" })]);

  const nt = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "noepic-new" } }, [icon("plus"), document.createTextNode("New ticket")]);
  nt.addEventListener("click", () => newTicket());
  head.append(nt);

  const filter = el("input", { class: "tsearch", attrs: { type: "search", id: "noepic-filter", placeholder: "Filter tickets", "aria-label": "Filter tickets" } });
  filter.value = state.neFilter;
  const sort = el("select", { class: "sel sel--sm", attrs: { "aria-label": "Sort by" } });
  for (const [v, label] of [["created", "Created"], ["priority", "Priority"], ["type", "Type"]]) sort.append(el("option", { text: label, attrs: { value: v } }));
  sort.value = state.neSort;
  const filterRow = el("div", { class: "tsearch__row" }, [filter, sort]);

  const all = el("button", { class: "btn btn--sm", text: "Select all", attrs: { type: "button" } });
  all.addEventListener("click", () => tick(shownRows().filter((r) => !isDraft(r)).map((r) => r.Issue.Key), true));
  const none = el("button", { class: "btn btn--sm", text: "Clear", attrs: { type: "button" } });
  none.addEventListener("click", () => tick([...state.ticked], false));
  const sel = el("span", { class: "ntools__sel" });
  const check = el("button", { class: "btn btn--sm btn--primary", attrs: { type: "button", id: "noepic-check" } }, [icon("sparkle"), document.createTextNode("Assess selected")]);
  check.addEventListener("click", checkSelected);
  const tools = el("div", { class: "ntools" });
  const cancel = el("button", { class: "btn btn--sm btn--danger", attrs: { type: "button", id: "assess-cancel" } }, [icon("x"), document.createTextNode("Cancel")]);
  cancel.addEventListener("click", async () => {
    try {
      await api.post("/api/assess/cancel");
    } catch (e) {
      toast(e.message, true);
    }
  });
  const add = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "noepic-attach" } }, [icon("folder"), document.createTextNode("Add to epic…")]);
  add.addEventListener("click", openEpicPicker);
  const newEpic = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "noepic-newepic" } }, [icon("plus"), document.createTextNode("New epic from selected")]);
  newEpic.addEventListener("click", newEpicFromSelected);
  // layoutTools rebuilds the tool row for the current tick / assess state; refreshList calls it.
  const layoutTools = () => {
    const prog = state.assess.epics[NOEPIC];
    const assessing = prog && ACTIVE.has(prog.state);
    const spacer = el("span", { class: "col__sp" });
    const progress = assessing ? [el("span", { class: "ntools__prog", text: "Assessing " + prog.done + " / " + prog.total }), cancel] : [];
    if (!state.ticked.size) tools.replaceChildren(spacer, all, ...progress);
    else tools.replaceChildren(sel, none, spacer, add, newEpic, ...(assessing ? progress : [check]));
  };

  const body = el("div", { class: "col__body", attrs: { id: "ticket-scroll" } });
  ui = { body, sel, check, count, add, newEpic, layoutTools };
  filter.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !filter.value) return;
    e.stopPropagation();
    filter.value = "";
    filter.dispatchEvent(new Event("input"));
  });
  filter.addEventListener("input", () => {
    state.neFilter = filter.value;
    refreshList();
    renderSuggestions(); // keeps the "Suggest groups for N tickets" label current
  });
  sort.addEventListener("change", () => set({ neSort: sort.value }));
  const note = state.noEpic.loading ? "Loading tickets without an epic…" : state.noEpic.truncated ? "Showing the newest 500 tickets without an epic. Older ones are not listed." : "";
  p.append(head, filterRow, ...(note ? [el("p", { class: "field__hint", text: note })] : []), tools, body);
  refreshList();
  ui.body.scrollTop = prevTop;
  if (epicTypeId === null) {
    api.get("/api/meta").then((m) => {
      epicTypeId = (m && m.epic_type_id) || "";
      refreshList();
    }).catch(() => {});
  }
  if (hadFocus) {
    filter.focus();
    filter.setSelectionRange(caret[0], caret[1]);
  }
}
