import { api } from "./api.js";
import { el, clear, icon } from "./dom.js";
import { state, set, hooks } from "./state.js";
import { ACTIVE } from "./assess.js";
import { renderViewSwitch } from "./noepic.js";

const pane = () => document.getElementById("epics-pane");

// epicHealth folds the epic's own verdict into its tickets' health, so an epic
// whose description needs work is never shown as good. tone: weak|flag|good|null.
export function epicHealth(ev) {
  const h = ev.Health || {};
  const own = ev.Assessment && ev.Assessment.Verdict;
  const stale = !!(h.Stale || ev.Stale);
  const ticketsDone = h.Assessed > 0 || !h.Total;
  if (!own && h.Assessed === 0) return { text: "not assessed", tone: null, stale: false };
  const parts = [];
  if (own === "not_ready") parts.push("epic needs work");
  if (h.NotReady > 0) parts.push(h.NotReady + " weak");
  else if (h.Assessed > 0 && h.Flagged > 0) parts.push(h.Flagged + " flagged");
  if (parts.length) return { text: parts.join(" · "), tone: own === "not_ready" || h.NotReady > 0 ? "weak" : "flag", stale };
  if (!own) return { text: "tickets good · epic not assessed", tone: null, stale };
  if (!ticketsDone) return { text: "epic good · tickets not assessed", tone: null, stale };
  return { text: "good", tone: "good", stale };
}

export async function loadEpics() {
  state.epics = (await api.get("/api/epics")) || [];
  state.epicsLoaded = true;
  renderViewSwitch();
  if (hooks.onData) hooks.onData();
  if (state.epicKey && !state.epics.some((e) => e.Epic.Key === state.epicKey)) {
    set({ epicKey: null, ticketKey: null, draftId: null });
  }
  renderEpics();
}

export const PRIS = ["highest", "high", "medium", "low", "lowest"];

// priorityPill returns a pill with the priority icon, or a plain pill for names outside the icon set.
export function priorityPill(name) {
  const slug = String(name).toLowerCase();
  if (!PRIS.includes(slug)) return el("span", { class: "pill", text: name });
  return el("span", { class: "pill pri--" + slug }, [icon("pri-" + slug), document.createTextNode(name)]);
}

export function sizePill(size) {
  return size ? el("span", { class: "pill pill--size", text: size }) : null;
}

function healthNode(ev) {
  const hs = epicHealth(ev);
  const ic = { weak: "alert-circle", flag: "alert", good: "check-circle" }[hs.tone] || "circle";
  const n = el("span", { class: "health" + (hs.tone ? " health--" + hs.tone : "") }, [icon(ic), document.createTextNode(hs.text)]);
  if (hs.stale) {
    n.append(el("span", { class: "health__chg" }, [document.createTextNode("· "), icon("clock"), document.createTextNode("changed since")]));
  }
  return n;
}

const PROG = {
  running: ["prog--run", "spin"],
  queued: ["prog--queued", "clock"],
  failed: ["prog--fail", "alert-circle"],
  done: ["prog--done", "check-circle"],
  cancelled: ["prog--cancel", "x"],
};

function progressNode(pr) {
  const [cls, ic] = PROG[pr.state] || PROG.queued;
  const counts = pr.total ? " " + pr.done + "/" + pr.total : "";
  const n = el("span", { class: "prog " + cls }, [icon(ic, "ic--sm"), document.createTextNode(pr.state + counts)]);
  if (pr.state === "running" && pr.total) {
    const bar = el("span", { class: "prog__bar", attrs: { role: "progressbar", "aria-label": "Assessment progress", "aria-valuemin": "0", "aria-valuemax": String(pr.total), "aria-valuenow": String(pr.done) } }, [el("i")]);
    bar.firstChild.style.width = Math.round((100 * pr.done) / pr.total) + "%";
    n.append(bar);
  }
  return n;
}

function skeleton() {
  const rows = [[40, 90, 55], [34, 76, 48], [38, 84, 60]];
  return rows.map((r) => {
    const d = el("div", { class: "epic epic--skel", attrs: { "aria-hidden": "true" } });
    r.forEach((w, i) => {
      const s = el("span", { class: "skel" });
      s.style.height = (i === 1 ? 14 : 12) + "px";
      s.style.width = w + "%";
      d.append(s);
    });
    return d;
  });
}

export function renderEpics() {
  if (state.view === "noepic") return;
  const p = clear(pane());
  const real = state.epics.filter((e) => e.Epic.Key !== "_orphans");
  p.setAttribute("aria-busy", state.epicsLoaded ? "false" : "true");
  const head = el("div", { class: "col__head" }, [el("span", { class: "col__title", text: "Epics" })]);
  if (state.epicsLoaded) head.append(el("span", { class: "col__count", text: String(real.length) }));
  head.append(el("span", { class: "col__sp" }));
  if (state.assess.running) {
    const c = el("button", { class: "btn btn--sm btn--danger", attrs: { type: "button", id: "assess-cancel" } }, [icon("x"), document.createTextNode("Cancel")]);
    c.addEventListener("click", () => hooks.cancelAssess && hooks.cancelAssess());
    head.append(c);
  } else {
    const all = el("button", { class: "btn btn--sm" + (state.epicsLoaded ? "" : " is-disabled"), attrs: { type: "button", id: "assess-all" } }, [icon("sparkle"), document.createTextNode("Assess all")]);
    if (!state.epicsLoaded) all.disabled = true;
    all.addEventListener("click", () => hooks.assessAll && hooks.assessAll());
    head.append(all);
  }
  p.append(head);
  const list = el("div", { class: "col__list" });
  if (!state.epicsLoaded) {
    for (const s of skeleton()) list.append(s);
    list.append(el("p", { class: "epic__tail", text: "Loading board…" }));
  }
  const select = (key) => set({ epicKey: key, ticketKey: null, draftId: null });
  for (const ev of real) {
    const key = ev.Epic.Key;
    const sel = key === state.epicKey;
    const b = el("button", { class: "epic" + (sel ? " epic--sel" : ""), attrs: { type: "button" } });
    if (sel) b.setAttribute("aria-current", "true");
    const pills = el("span", { class: "pills" }, [ev.Epic.Priority ? priorityPill(ev.Epic.Priority) : null, sizePill(ev.Epic.Size)]);
    b.append(
      el("span", { class: "epic__top" }, [el("span", { class: "key", text: key }), pills]),
      el("span", { class: "epic__title", text: ev.Epic.Summary }),
      healthNode(ev),
    );
    const pr = state.assess.epics[key];
    if (pr) b.append(progressNode(pr));
    b.addEventListener("click", () => select(key));
    const busy = ACTIVE.has(pr?.state);
    const as = el("button", { class: "btn btn--sm btn--icon epic__assess", attrs: { type: "button", "aria-label": "Assess tickets in " + key } }, [icon(busy ? "spin" : "sparkle")]);
    if (busy) as.disabled = true;
    else as.addEventListener("click", () => hooks.assessEpic && hooks.assessEpic(key));
    list.append(el("div", { class: "epic-item" }, [b, as]));
  }
  if (state.epicsLoaded && !real.length) list.append(el("p", { class: "epic__tail", text: "No epics on this board." }));
  const orph = state.epics.find((e) => e.Epic.Key === "_orphans");
  if (orph) {
    const sel = state.epicKey === "_orphans";
    list.append(el("div", { class: "sect", text: "Drafts" }));
    const b = el("button", { class: "epic epic--orphan" + (sel ? " epic--sel" : ""), attrs: { type: "button" } }, [
      el("span", { class: "epic__top" }, [el("span", { class: "chip chip--draft" }, [icon("pencil"), document.createTextNode("DRAFT")])]),
      el("span", { class: "epic__title", text: "Orphaned drafts" }),
      el("span", { class: "health", text: "Not linked to an epic" }),
    ]);
    if (sel) b.setAttribute("aria-current", "true");
    b.addEventListener("click", () => select("_orphans"));
    list.append(b);
  }
  p.append(el("div", { class: "col__body" }, [list]));
}
