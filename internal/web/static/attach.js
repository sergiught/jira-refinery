import { api } from "./api.js";
import { el, clear, icon, toast as domToast } from "./dom.js";
import { state, set } from "./state.js";
import { loadNoEpic, tick } from "./noepic.js";
import { loadTickets } from "./tickets.js";

// attachErrors maps a ticket key to the JIRA error from its last failed attach; noepic.js shows it under the row.
export const attachErrors = new Map();

const toast = (msg, bad) => domToast(msg, "attach", bad);
let dlg = null;

function ensure() {
  if (dlg) return dlg;
  dlg = document.getElementById("attach-dialog");
  dlg.addEventListener("click", (e) => {
    if (e.target === dlg) dlg.close();
  });
  return dlg;
}

const tickedRows = () => state.noEpic.rows.filter((r) => state.ticked.has(r.Issue.Key));
const projectOf = (key) => String(key).slice(0, String(key).lastIndexOf("-"));
const epicProject = (e) => e.Epic.ProjectKey || projectOf(e.Epic.Key);
const ticketProject = (r) => r.Issue.ProjectKey || projectOf(r.Issue.Key);

// openEpicPicker shows a modal listing the epics; confirming attaches the ticked tickets to the chosen one.
export function openEpicPicker() {
  const keys = [...state.ticked];
  if (!keys.length) return;
  const d = ensure();
  const projects = new Set(tickedRows().map(ticketProject));
  const epics = state.epics.filter((e) => e.Epic.Key !== "_orphans");
  let chosen = state.attachTarget && epics.some((e) => e.Epic.Key === state.attachTarget) ? state.attachTarget : null;

  const close = el("button", { class: "btn btn--ghost btn--icon btn--sm", attrs: { type: "button", "aria-label": "Close" } }, [icon("x")]);
  close.addEventListener("click", () => d.close());
  const filter = el("input", { class: "tsearch", attrs: { type: "search", placeholder: "Filter epics", "aria-label": "Filter epics" } });
  const list = el("ul", { class: "dlg__list" });
  const err = el("p", { class: "dlg__error", attrs: { role: "alert" } });
  const ok = el("button", { class: "btn btn--primary", attrs: { type: "button", id: "attach-confirm" }, text: "Add" });
  const cancel = el("button", { class: "btn", attrs: { type: "button" }, text: "Cancel" });
  cancel.addEventListener("click", () => d.close());

  const draw = () => {
    const q = filter.value.trim().toLowerCase();
    list.replaceChildren();
    for (const e of epics) {
      if (q && !(e.Epic.Key + " " + e.Epic.Summary).toLowerCase().includes(q)) continue;
      const li = el("li", { class: "dlg__row dlg__row--pick" + (e.Epic.Key === chosen ? " is-sel" : "") });
      const rb = el("input", { attrs: { type: "radio", name: "attach-epic", "aria-label": e.Epic.Key } });
      rb.checked = e.Epic.Key === chosen;
      li.append(rb, el("span", { class: "key", text: e.Epic.Key }), el("span", { class: "dlg__path", text: e.Epic.Summary || "" }));
      if (!(projects.size === 1 && projects.has(epicProject(e)))) li.append(el("span", { class: "chip chip--flag", text: "other project" }));
      li.addEventListener("click", () => {
        chosen = e.Epic.Key;
        draw();
      });
      list.append(li);
    }
    if (!list.children.length) list.append(el("li", { class: "dlg__none", text: "No epics match." }));
    ok.disabled = !chosen;
  };
  filter.addEventListener("input", draw);
  ok.addEventListener("click", async () => {
    if (!chosen) return;
    if (!window.confirm("Add " + keys.length + " tickets to " + chosen + "?")) return;
    ok.disabled = true;
    err.textContent = "";
    try {
      await attach(keys, chosen);
      d.close();
    } catch (e) {
      if (e.code !== "jira_auth") err.textContent = e.message;
      ok.disabled = false;
    }
  });

  clear(d).append(
    el("div", { class: "dlg__head" }, [el("div", { class: "dlg__titles" }, [el("h2", { class: "dlg__title", text: "Add " + keys.length + " to epic", attrs: { id: "attach-title" } })]), close]),
    el("div", { class: "dlg__body" }, [filter, list, err]),
    el("div", { class: "dlg__foot" }, [el("span", { class: "dlg__sp" }), cancel, ok]),
  );
  draw();
  d.showModal();
  filter.focus();
}

async function attach(keys, epic) {
  const res = await api.post("/api/noepic/attach", { keys, epic });
  const added = res.added || [];
  const failed = res.failed || {};
  const dropped = res.dropped || {};
  const total = added.length + Object.keys(failed).length + Object.keys(dropped).length;
  for (const k of [...added, ...Object.keys(dropped)]) attachErrors.delete(k);
  for (const [k, m] of Object.entries(failed)) attachErrors.set(k, m);
  let msg = added.length + " of " + total + " added to " + epic;
  const dk = Object.entries(dropped);
  if (dk.length) msg += "; skipped " + dk.map(([k, why]) => k + " (" + why + ")").join(", ");
  tick([...added, ...Object.keys(dropped)], false);
  set({ attachTarget: null });
  toast(msg, Object.keys(failed).length > 0);
  loadNoEpic().catch(() => {});
  loadTickets().catch(() => {});
}

// newEpicFromSelected creates an epic draft holding the ticked tickets and opens it.
export async function newEpicFromSelected() {
  const rows = tickedRows();
  if (!rows.length) return;
  const pre = state.epicPrefill;
  try {
    const d = await api.post("/api/drafts", {
      EpicKey: "",
      Kind: "epic",
      ProjectKey: ticketProject(rows[0]),
      TicketKeys: rows.map((r) => r.Issue.Key),
      Summary: (pre && pre.title) || "New epic",
      DescriptionMD: (pre && pre.description_md) || "",
    });
    state.epicPrefill = null;
    set({ draftId: d.id ?? d.ID, ticketKey: null });
    loadNoEpic().catch(() => {});
  } catch (e) {
    if (e.code !== "jira_auth") toast(e.message, true);
  }
}
