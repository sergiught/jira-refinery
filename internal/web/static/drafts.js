import { api } from "./api.js";
import { el, clear, toast } from "./dom.js";
import { state, set } from "./state.js";
import { loadTickets } from "./tickets.js";

const pane = () => document.getElementById("detail-pane");
let seq = 0;

function select(label, values, current, withBlank) {
  const s = el("select", { attrs: { "aria-label": label } });
  if (withBlank) s.append(el("option", { text: "—", attrs: { value: "" } }));
  const vals = values.slice();
  if (current && !vals.includes(current)) vals.push(current);
  for (const v of vals) s.append(el("option", { text: v, attrs: { value: v } }));
  s.value = current || "";
  return s;
}

function field(label, node) {
  return el("label", { class: "field" }, [el("span", { class: "muted", text: label }), node]);
}

export async function renderDraft() {
  const my = ++seq;
  const id = state.draftId;
  let d, meta;
  try {
    [d, meta] = await Promise.all([api.get("/api/drafts/" + id), api.get("/api/meta")]);
  } catch (e) {
    if (my !== seq) return;
    clear(pane()).append(el("div", { class: "pad error", text: "Could not load draft: " + e.message }));
    return;
  }
  if (my !== seq || !d) return;
  const types = (meta && meta.issue_types) || [];
  // Allowed sizes/priorities come from the draft's own issue type when listed, else the default type.
  const t = types.find((x) => x.ID === d.IssueTypeID) || types[0] || {};

  const summary = el("input", { attrs: { type: "text", "aria-label": "Summary" } });
  summary.value = d.Summary || "";
  const type = el("select", { attrs: { "aria-label": "Issue type" } });
  for (const x of types) type.append(el("option", { text: x.Name, attrs: { value: x.ID } }));
  type.value = d.IssueTypeID || (types[0] ? types[0].ID : "");
  const prio = select("Priority", t.Priorities || [], d.Priority, true);
  const size = select("Size", t.Sizes || [], d.Size, true);
  const desc = el("textarea", { class: "draft-desc", attrs: { rows: "14", "aria-label": "Description" } });
  desc.value = d.DescriptionMD || "";
  const err = el("div", { class: "error" });
  err.hidden = true;
  const showErr = (m) => {
    err.textContent = m || "";
    err.hidden = !m;
  };

  const save = async () => {
    await api.put("/api/drafts/" + id, {
      EpicKey: d.EpicKey, IssueTypeID: type.value, Summary: summary.value,
      DescriptionMD: desc.value, Priority: prio.value, Size: size.value,
    });
  };
  const btn = (text, bid, fn) => {
    const b = el("button", { text, attrs: { type: "button", id: bid } });
    b.addEventListener("click", async () => {
      showErr("");
      const all = b.parentNode.querySelectorAll("button");
      all.forEach((x) => (x.disabled = true));
      try {
        await fn();
      } catch (e) {
        if (e.code !== "jira_auth") showErr(e.message);
      } finally {
        all.forEach((x) => (x.disabled = false));
      }
    });
    return b;
  };
  const bar = el("div", { class: "actions" }, [
    btn("Save", "draft-save", async () => {
      await save();
      toast("Draft saved", "draft");
      loadTickets().catch(() => {});
    }),
    btn("Push to JIRA", "draft-push", async () => {
      await save();
      const r = await api.post("/api/drafts/" + id + "/push");
      toast("Created " + r.key + (r.warning ? " (" + r.warning + ")" : ""), "draft");
      set({ draftId: null, ticketKey: r.key });
      loadTickets().catch(() => {});
    }),
    btn("Discard", "draft-discard", async () => {
      if (!window.confirm("Discard this draft?")) return;
      await api.del("/api/drafts/" + id);
      toast("", "draft");
      set({ draftId: null });
      loadTickets().catch(() => {});
    }),
  ]);

  clear(pane()).append(
    el("div", { class: "pad draft-editor" }, [
      el("h2", {}, [el("span", { class: "pill draft-pill", text: "DRAFT" }), document.createTextNode(" in " + d.EpicKey)]),
      field("Summary", summary),
      el("div", { class: "field-row" }, [field("Type", type), field("Priority", prio), field("Size", size)]),
      field("Description (Markdown)", desc),
      err,
      bar,
    ]),
  );
}
