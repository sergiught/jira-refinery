import { api } from "./api.js";
import { el, clear, icon, toast as domToast } from "./dom.js";
import { state, set } from "./state.js";
import { empty } from "./tickets.js";
import { tick, refreshList, shownRows, isDraft, noEpicPending } from "./noepic.js";

const toast = (msg, bad) => domToast(msg, "suggest", bad);
const ACTIVE = new Set(["queued", "running"]);

let suggestions = [];
let prog = { done: 0, total: 0, state: "" };
let seq = 0;

const suggestBusy = () => ACTIVE.has(prog.state);

function redraw() {
  if (state.view === "noepic") renderSuggestions();
  refreshList();
}

export async function loadSuggestions() {
  const my = ++seq;
  const v = await api.get("/api/suggestions");
  if (my !== seq) return; // newer request superseded this one
  suggestions = Array.isArray(v) ? v : [];
  redraw();
}

// loadSuggestStatus syncs progress from the server; used on load and on every SSE (re)open.
export async function loadSuggestStatus() {
  prog = (await api.get("/api/suggest/status")) || { done: 0, total: 0, state: "" };
  redraw();
}

export function onSuggestEvent(type, d) {
  if (type === "suggest.progress" && d) {
    prog = d;
    redraw();
    if (d.state === "failed" && d.message) toast("Suggesting groups failed. " + d.message, true);
  } else if (type === "suggestions.saved" || type === "noepic.changed") {
    loadSuggestions().catch(() => {});
  }
}

// startSuggest asks Claude to group the given (non-draft) ticket keys.
async function startSuggest(keys) {
  if (!keys.length) return;
  try {
    toast("");
    await api.post("/api/suggest", { keys });
  } catch (e) {
    if (e.code !== "jira_auth") toast(e.message, true);
  }
}

// use ticks the suggestion's tickets that are still listed and primes the attach / new-epic flow. It writes nothing.
function use(s) {
  const listed = new Set(state.noEpic.rows.map((r) => r.Issue.Key));
  const keys = s.items.map((i) => i.key).filter((k) => listed.has(k));
  if (keys.length) {
    state.ticked.clear();
    tick(keys, true);
  }
  if (s.kind === "existing") set({ attachTarget: s.epic_key, epicPrefill: null });
  else set({ attachTarget: null, epicPrefill: { title: s.title || "", description_md: s.description_md || "" } });
  if (!keys.length) {
    toast("None of these tickets are still without an epic", true);
    return;
  }
  toast(keys.length + " tickets ticked. Use " + (s.kind === "existing" ? "Add to epic" : "New epic from selected") + ".");
}

async function dismiss(s) {
  try {
    await api.del("/api/suggestions/" + s.id);
    await loadSuggestions();
  } catch (e) {
    toast(e.message, true);
  }
}

function card(s) {
  const summaries = new Map(state.noEpic.rows.map((r) => [r.Issue.Key, r.Issue.Summary]));
  const isNew = s.kind !== "existing";
  const head = el("div", { class: "scard__head" }, [
    el("span", { class: "chip chip--flag", text: isNew ? "NEW EPIC" : s.epic_key }),
    el("span", { class: "scard__title", text: isNew ? "New epic: " + (s.title || "Untitled") : s.epic_summary || "" }),
  ]);
  const list = el("ul", { class: "scard__items" });
  for (const it of s.items) {
    const li = el("li", { class: summaries.has(it.key) ? "" : "is-gone", attrs: { title: it.reason || "" } }, [
      el("span", { class: "key", text: it.key }),
      el("span", { class: "scard__sum", text: summaries.get(it.key) || "no longer in list" }),
      it.reason ? el("span", { class: "scard__why", text: it.reason }) : null,
    ]);
    list.append(li);
  }
  const useBtn = el("button", { class: "btn btn--sm btn--primary", text: "Use", attrs: { type: "button" } });
  useBtn.addEventListener("click", () => use(s));
  const dis = el("button", { class: "btn btn--sm", text: "Dismiss", attrs: { type: "button" } });
  dis.addEventListener("click", () => dismiss(s));
  const n = s.items.length;
  return el("div", { class: "scard" }, [head, isNew && s.description_md ? el("p", { class: "scard__desc", text: s.description_md }) : null, s.reason ? el("p", { class: "scard__reason", text: s.reason }) : null, el("span", { class: "scard__n", text: n + (n === 1 ? " ticket" : " tickets") }), list, el("div", { class: "scard__act" }, [useBtn, dis])]);
}

const listedKeys = () => shownRows().filter((r) => !isDraft(r)).map((r) => r.Issue.Key);

export function renderSuggestions() {
  const rail = document.getElementById("epics-pane");
  const prev = rail.querySelector(".scards");
  const prevTop = prev ? prev.scrollTop : 0;
  clear(rail);
  rail.removeAttribute("aria-busy");
  const head = el("div", { class: "col__head" }, [el("span", { class: "col__title", text: "Suggestions" })]);
  if (suggestions.length) {
    const again = el("button", { class: "btn btn--sm btn--ghost", text: "Suggest again", attrs: { type: "button", id: "suggest-again" } });
    again.disabled = suggestBusy();
    again.addEventListener("click", () => startSuggest(listedKeys()));
    head.append(el("span", { class: "col__sp" }), again);
  }
  rail.append(head);
  if (suggestBusy()) {
    const cancel = el("button", { class: "btn btn--sm btn--danger", attrs: { type: "button", id: "suggest-cancel" } }, [icon("x"), document.createTextNode("Cancel")]);
    cancel.addEventListener("click", async () => {
      try {
        await api.post("/api/suggest/cancel");
      } catch (e) {
        toast(e.message, true);
      }
    });
    const pct = prog.total ? Math.round((100 * prog.done) / prog.total) : 0;
    const bar = el("span", { class: "prog__bar" }, [el("i", { attrs: { style: "width:" + pct + "%" } })]);
    rail.append(el("div", { class: "sprog" }, [el("span", { class: "ntools__prog", text: "Suggesting " + prog.done + " / " + prog.total }), bar, cancel]));
  }
  if (prog.state === "failed" && prog.message) rail.append(el("div", { class: "sprog sprog--bad", text: "Suggesting groups failed. " + prog.message }));
  if (!suggestions.length) {
    const keys = listedKeys();
    const go = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "noepic-suggest" } }, [icon("sparkle"), document.createTextNode("Suggest groups for " + keys.length + " tickets")]);
    go.disabled = !keys.length || suggestBusy() || noEpicPending();
    go.addEventListener("click", () => startSuggest(listedKeys()));
    const card = empty("sparkle", "Nothing suggested yet", "Suggest groups asks Claude to propose existing epics to add the listed tickets to, or new epics to create. Nothing is written to JIRA until you add them.");
    card.append(go);
    rail.append(card);
    return;
  }
  const cards = el("div", { class: "col__body scards" }, suggestions.map(card));
  rail.append(cards);
  cards.scrollTop = prevTop;
}
