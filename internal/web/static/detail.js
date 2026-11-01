import { api } from "./api.js";
import { el, clear, relTime, toast } from "./dom.js";
import { state, set, hooks } from "./state.js";
import { loadTickets } from "./tickets.js";
import { loadEpics } from "./epics.js";
import { renderDraft } from "./drafts.js";
import { healthText } from "./epics.js";

const pane = () => document.getElementById("detail-pane");
let seq = 0;

export async function renderDetail() {
  const my = ++seq;
  if (state.draftId && !state.ticketKey) return renderDraft();
  if (!state.ticketKey) return renderOverview();
  const key = state.ticketKey;
  let tv;
  try {
    tv = await api.get("/api/tickets/" + encodeURIComponent(key));
  } catch (e) {
    if (my !== seq) return;
    clear(pane()).append(el("div", { class: "pad error", text: "Could not load " + key + ": " + e.message }));
    return;
  }
  if (my !== seq) return;
  renderTicket(tv);
}

function renderOverview() {
  const p = clear(pane());
  const ev = state.epics.find((e) => e.Epic.Key === state.epicKey);
  if (!ev) {
    p.append(el("div", { class: "muted pad", text: "Select an epic." }));
    return;
  }
  const box = el("div", { class: "pad" });
  box.append(el("h2", { text: ev.Epic.Key === "_orphans" ? "Orphaned drafts" : ev.Epic.Key + " " + ev.Epic.Summary }));
  box.append(el("p", { class: ev.Summary ? "" : "muted", text: ev.Summary ? ev.Summary.Summary : "Not assessed yet" }));
  const h = ev.Health || {};
  box.append(el("p", { class: "muted", text: healthText(h) }));
  box.append(
    el("p", { text: ["Total " + h.Total, "not ready " + h.NotReady, "flagged " + h.Flagged, "assessed " + h.Assessed, (h.Stale ? "changed since" : "")].filter(Boolean).join(" · ") }),
  );
  if (ev.Epic.Key !== "_orphans") {
    const b = el("button", { text: "Assess epic", attrs: { type: "button", id: "assess-epic" } });
    b.addEventListener("click", () => hooks.assessEpic && hooks.assessEpic(ev.Epic.Key));
    box.append(b);
    const h2 = ev.Health || {};
    if (h2.Assessed > 0 && (h2.Assessed < h2.Total || h2.Stale)) {
      const r = el("button", { text: "Resume (only missing/changed)", attrs: { type: "button", id: "assess-resume" } });
      r.addEventListener("click", () => hooks.assessEpic && hooks.assessEpic(ev.Epic.Key, true));
      box.append(document.createTextNode(" "), r);
    }
  }
  p.append(box);
}

export function onDetailEvent(type, d) {
  if (type === "draft.deleted" && d && state.draftId && (d.id === state.draftId || d.ID === state.draftId)) set({ draftId: null });
  if (type === "edit.proposed" && d) staleSeen.delete(d.key);
  if (type === "edit.proposed" && d && state.ticketKey && d.key === state.ticketKey) renderDetail().catch(() => {});
}

// Issue keys whose last push hit a stale 409: the next Push press is the confirmation.
const staleSeen = new Set();

// pushEdit posts the push. A first stale 409 returns "stale" (caller re-renders so the user can review);
// the next press sends accept_stale. A lossy 409 is answered with a confirm that re-posts with accept_loss.
async function pushEdit(key) {
  const opts = {};
  if (staleSeen.has(key)) opts.accept_stale = true;
  for (;;) {
    try {
      await api.post("/api/edits/" + encodeURIComponent(key) + "/push", opts);
      staleSeen.delete(key);
      return true;
    } catch (e) {
      if (e.status === 409 && e.code === "stale" && !opts.accept_stale) {
        staleSeen.add(key);
        return "stale";
      } else if (e.status === 409 && e.code === "lossy" && !opts.accept_loss) {
        const u = (Array.isArray(e.unsupported) ? e.unsupported : []).join(", ");
        if (!window.confirm("Pushing will remove content this tool can't edit: " + u + ". Push anyway?")) return false;
        opts.accept_loss = true;
      } else {
        throw e;
      }
    }
  }
}

function editBox(tv) {
  const e = tv.Edit;
  const d = tv.Detail;
  const box = el("div", { class: "proposed" }, [el("strong", { text: "Proposed by Claude" })]);
  if (tv.EditStale) box.append(el("span", { class: "chip stale", text: "ticket changed since" }));
  const p = e.Proposed || {};
  const rows = [["Summary", d.Summary, p.Summary], ["Priority", d.Priority, p.Priority], ["Size", d.Size, p.Size]];
  for (const [name, oldV, newV] of rows) {
    if (newV == null) continue;
    box.append(el("div", { text: name + ": " + (oldV || "—") + " → " + newV }));
  }
  if (p.DescriptionMD != null && tv.Unsupported && tv.Unsupported.length) {
    box.append(el("div", { class: "error", text: "Pushing this edit will remove content this tool can't edit: " + tv.Unsupported.join(", ") + "." }));
  }
  if (tv.EditDiff && tv.EditDiff.length) {
    const pre = el("div", { class: "diff" });
    for (const l of tv.EditDiff) {
      const op = l.Op === "+" ? "add" : l.Op === "-" ? "del" : "eq";
      pre.append(el("div", { class: "diff-line " + op, text: (l.Op === "=" ? " " : l.Op) + " " + l.Text }));
    }
    box.append(pre);
  }
  const err = el("div", { class: "error" });
  err.hidden = true;
  const push = el("button", { text: "Push", attrs: { type: "button", id: "edit-push" } });
  const disc = el("button", { text: "Discard", attrs: { type: "button", id: "edit-discard" } });
  const run = (fn) => async () => {
    err.hidden = true;
    push.disabled = disc.disabled = true;
    try {
      await fn();
    } catch (x) {
      if (x.code !== "jira_auth") {
        err.textContent = x.message;
        err.hidden = false;
      }
    } finally {
      push.disabled = disc.disabled = false;
    }
  };
  push.addEventListener("click", run(async () => {
    const r = await pushEdit(d.Key);
    if (r === "stale") {
      await renderDetail();
    } else if (r) {
      toast("Pushed " + d.Key, "draft");
      await renderDetail();
      loadTickets().catch(() => {});
      loadEpics().catch(() => {});
    }
  }));
  disc.addEventListener("click", run(async () => {
    await api.del("/api/edits/" + encodeURIComponent(d.Key));
    staleSeen.delete(d.Key);
    await renderDetail();
    loadTickets().catch(() => {});
    loadEpics().catch(() => {});
  }));
  if (staleSeen.has(d.Key)) {
    box.append(el("div", { class: "error", text: "Ticket changed in JIRA. Review the description above, then press Push again." }));
  }
  box.append(err, el("div", { class: "actions" }, [push, disc]));
  return box;
}

function pill(text, cls) {
  return text ? el("span", { class: "pill " + (cls || ""), text }) : null;
}

function renderTicket(tv) {
  const d = tv.Detail;
  const p = clear(pane());
  const box = el("div", { class: "pad" });
  box.append(el("h2", {}, [el("span", { class: "key", text: d.Key }), document.createTextNode(" "), el("span", { text: d.Summary })]));
  const pills = el("div", { class: "pills" }, [
    pill(d.Priority, "prio"), pill(d.Size, "size"), pill(d.Status, "status"), pill(d.Assignee ? "@ " + d.Assignee : "unassigned", ""),
  ]);
  if (typeof d.BrowseURL === "string" && /^https?:\/\//.test(d.BrowseURL)) {
    const a = el("a", { text: "Open in JIRA ↗" });
    a.setAttribute("href", d.BrowseURL);
    a.setAttribute("target", "_blank");
    a.setAttribute("rel", "noopener noreferrer");
    pills.append(a);
  }
  box.append(pills);
  if (tv.Edit) box.append(editBox(tv));

  const a = tv.Assessment;
  if (a) {
    const v = el("div", { class: "verdict " + (a.Verdict === "ready" ? "ready" : "notready") });
    v.append(el("strong", { text: a.Verdict === "ready" ? "Ready" : "Not ready" }));
    if (a.Reason) v.append(el("div", { text: a.Reason }));
    if (a.Missing && a.Missing.length) v.append(el("div", { class: "muted", text: "Missing: " + a.Missing.join(", ") }));
    v.append(el("div", { class: "muted", text: tv.Stale ? "changed since assessed " + relTime(a.AssessedAt) : "assessed " + relTime(a.AssessedAt) }));
    box.append(v);
  }

  box.append(el("h3", { text: "Description" }));
  const desc = el("div", { class: "html" });
  if (d.DescriptionHTML) desc.innerHTML = d.DescriptionHTML; // server-sanitized
  else desc.append(el("span", { class: "muted", text: "No description." }));
  box.append(desc);

  if (d.Comments && d.Comments.length) {
    box.append(el("h3", { text: "Comments" }));
    for (const c of d.Comments) {
      const body = el("div", { class: "html" });
      body.innerHTML = c.HTML; // server-sanitized
      box.append(el("div", { class: "comment" }, [el("div", { class: "muted", text: c.Author + " · " + relTime(c.Created) }), body]));
    }
  }
  if (d.Links && d.Links.length) {
    box.append(el("h3", { text: "Links" }));
    const ul = el("ul");
    for (const l of d.Links) ul.append(el("li", { text: l.Type + " (" + l.Direction + ") " + l.Key + " " + l.Summary }));
    box.append(ul);
  }
  if (d.Subtasks && d.Subtasks.length) {
    box.append(el("h3", { text: "Subtasks" }));
    const ul = el("ul");
    for (const s of d.Subtasks) ul.append(el("li", { text: s.Key + " " + s.Summary + " [" + s.Status + "]" }));
    box.append(ul);
  }
  p.append(box);
}
