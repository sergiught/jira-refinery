import { api } from "./api.js";
import { el, clear, relTime } from "./dom.js";
import { state, hooks } from "./state.js";
import { healthText } from "./epics.js";

const pane = () => document.getElementById("detail-pane");
let seq = 0;

export async function renderDetail() {
  const my = ++seq;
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
