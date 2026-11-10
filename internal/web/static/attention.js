import { api } from "./api.js";
import { el, clear } from "./dom.js";
import { state } from "./state.js";
import { rowNode, empty } from "./tickets.js";
import { renderViewSwitch } from "./noepic.js";

const pane = () => document.getElementById("tickets-pane");

export async function loadAttention() {
  state.attention = ((await api.get("/api/attention")) || {}).rows || [];
  state.attentionLoaded = true;
  renderViewSwitch();
  if (state.view === "attention") renderAttention();
}

// renderAttention lists every ticket on the board that needs attention, grouped by epic in server order.
export function renderAttention() {
  if (state.view !== "attention") return;
  const prev = document.getElementById("ticket-scroll");
  const prevTop = prev ? prev.scrollTop : 0;
  const p = clear(pane());
  p.removeAttribute("aria-busy");
  const head = el("div", { class: "col__head" }, [
    el("span", { class: "col__title", text: "Attention" }),
    state.attentionLoaded ? el("span", { class: "col__count", text: String(state.attention.length) }) : null,
    el("span", { class: "col__sp" }),
  ]);
  const body = el("div", { class: "col__body", attrs: { id: "ticket-scroll" } });
  p.append(head, body);
  if (!state.attention.length) {
    body.append(state.attentionLoaded
      ? empty("check-circle", "Nothing needs attention", "No ticket is blocked, stuck, not ready or changed since it was assessed.")
      : empty("file", "Loading…"));
    return;
  }
  const lists = new Map(); // EpicKey -> its list, in order of first appearance
  for (const r of state.attention) {
    let list = lists.get(r.EpicKey);
    if (!list) {
      body.append(el("div", { class: "grp" }, r.EpicKey
        ? [el("span", { class: "key", text: r.EpicKey }), document.createTextNode(r.EpicSummary || "")]
        : [document.createTextNode("No epic")]));
      list = el("div", { class: "col__list" });
      lists.set(r.EpicKey, list);
      body.append(list);
    }
    list.append(rowNode(r.Row));
  }
  body.scrollTop = prevTop;
}
