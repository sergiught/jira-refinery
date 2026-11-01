import { api } from "./api.js";
import { el, clear } from "./dom.js";
import { state, set, hooks } from "./state.js";

const pane = () => document.getElementById("epics-pane");

export function healthText(h) {
  if (!h || h.Assessed === 0) return "not assessed";
  let s;
  if (h.NotReady > 0) s = h.NotReady + " weak";
  else if (h.Flagged > 0) s = h.Flagged + " flagged";
  else s = "good";
  if (h.Stale) s += " · changed since";
  return s;
}

export async function loadEpics() {
  state.epics = (await api.get("/api/epics")) || [];
  if (state.epicKey && !state.epics.some((e) => e.Epic.Key === state.epicKey)) {
    set({ epicKey: null, ticketKey: null, draftId: null });
  }
  renderEpics();
}

export function renderEpics() {
  const p = clear(pane());
  const head = el("div", { class: "pane-head" }, [el("strong", { text: "Epics" })]);
  const all = el("button", { text: "Assess all", attrs: { type: "button", id: "assess-all" } });
  all.addEventListener("click", () => hooks.assessAll && hooks.assessAll());
  head.append(all);
  if (state.assess.running) {
    const c = el("button", { text: "Cancel", attrs: { type: "button", id: "assess-cancel" } });
    c.addEventListener("click", () => hooks.cancelAssess && hooks.cancelAssess());
    head.append(c);
  }
  p.append(head);
  const list = el("ul", { class: "list" });
  for (const ev of state.epics) {
    const key = ev.Epic.Key;
    const li = el("li", { class: "epic" + (key === state.epicKey ? " selected" : "") });
    li.append(
      el("div", {}, [el("span", { class: "key", text: key === "_orphans" ? "" : key }), el("span", { text: key === "_orphans" ? "Orphaned drafts" : " " + ev.Epic.Summary })]),
    );
    const t = healthText(ev.Health);
    const pr = state.assess.epics[key];
    if (pr) {
      const counts = pr.total ? " · " + pr.done + "/" + pr.total : "";
      li.append(el("div", { class: "progress " + pr.state, text: key + counts + " · " + pr.state }));
    }
    li.append(el("div", { class: "health " + (t === "good" ? "good" : t.includes("weak") ? "weak" : "muted"), text: t }));
    li.addEventListener("click", () => set({ epicKey: key, ticketKey: null, draftId: null }));
    list.append(li);
  }
  if (!state.epics.length) list.append(el("li", { class: "muted pad", text: "No epics on this board." }));
  p.append(list);
}
