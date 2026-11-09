import { api } from "./api.js";
import { el, clear, icon, toast } from "./dom.js";
import { state, set } from "./state.js";
import { loadTickets } from "./tickets.js";
import { loadEpics } from "./epics.js";
import { attachErrors } from "./attach.js";

const pane = () => document.getElementById("detail-pane");
let seq = 0;

const text = (t) => document.createTextNode(t);

function selectField(id, label, values, current, withBlank) {
  const s = el("select", { class: "sel", attrs: { id, "aria-label": label } });
  if (withBlank) s.append(el("option", { text: "\u2014", attrs: { value: "" } }));
  const vals = values.slice();
  if (current && !vals.includes(current)) vals.push(current);
  for (const v of vals) s.append(el("option", { text: v, attrs: { value: v } }));
  s.value = current || "";
  return s;
}

function field(id, label, control, hint) {
  const l = el("label", { class: "field__l", text: label, attrs: { for: id } });
  if (hint) l.append(el("i", { text: hint }));
  return el("div", { class: "field" }, [l, control.tagName === "SELECT" ? el("div", { class: "selwrap" }, [control, icon("chev-down")]) : control]);
}

export async function renderDraft() {
  const my = ++seq;
  // "new" is a blank draft that exists only in this form until the first Save or Push.
  let id = state.draftId === "new" ? null : state.draftId;
  let d, meta;
  const prefill = id ? null : state.draftSeed; // one-shot seed for a new draft (No epic view)
  if (prefill) state.draftSeed = null;
  try {
    [d, meta] = await Promise.all([id ? api.get("/api/drafts/" + id) : prefill ? { ...prefill } : { EpicKey: state.epicKey }, api.get("/api/meta")]);
  } catch (e) {
    if (my !== seq) return;
    const p = clear(pane());
    p.classList.remove("is-empty");
    p.append(
      el("div", { class: "dbody" }, [
        el("div", { class: "notice notice--lossy", attrs: { role: "alert" } }, [icon("alert-circle"), el("div", { class: "notice__body" }, [el("span", { text: "Could not load draft: " + e.message })])]),
      ]),
    );
    return;
  }
  if (my !== seq || !d) return;
  const types = (meta && meta.issue_types) || [];
  // A blank draft starts as the server's default type: Story when listed, else the first type.
  if (!d.IssueTypeID) d.IssueTypeID = (types.find((x) => x.Name === "Story") || types[0] || {}).ID || "";
  // Allowed sizes/priorities come from the draft's own issue type when listed, else the default type.
  const t = types.find((x) => x.ID === d.IssueTypeID) || types[0] || {};

  const summary = el("input", { class: "input", attrs: { type: "text", id: "d-sum" } });
  summary.value = d.Summary || "";
  const type = el("select", { class: "sel", attrs: { id: "d-type" } });
  for (const x of types) type.append(el("option", { text: x.Name, attrs: { value: x.ID } }));
  type.value = d.IssueTypeID || (types[0] ? types[0].ID : "");
  const prio = selectField("d-pri", "Priority", t.Priorities || [], d.Priority, true);
  const size = selectField("d-size", "Size", t.Sizes || [], d.Size, true);
  const desc = el("textarea", { class: "textarea draft-desc", attrs: { id: "d-desc" } });
  desc.value = d.DescriptionMD || "";
  // A no-epic draft belongs to a project: pick it when the board has several.
  const projects = (meta && meta.projects) || [];
  const isEpic = d.Kind === "epic";
  const noEpic = d.EpicKey === "" && !isEpic;
  let project = d.ProjectKey || projects[0] || "";
  let projectSel = null;
  if (noEpic && projects.length > 1) {
    projectSel = selectField("d-proj", "Project", projects, project, false);
    project = projectSel.value;
  }
  const controls = { summary, size, priority: prio, type, description: desc };

  const errMsg = el("span");
  const err = el("div", { class: "notice notice--lossy", attrs: { role: "alert" } }, [icon("alert-circle"), el("div", { class: "notice__body" }, [errMsg])]);
  err.hidden = true;
  const showErr = (m) => {
    errMsg.textContent = m || "";
    err.hidden = !m;
    // Flag the field the server complained about (matched by name in the message).
    for (const [name, c] of Object.entries(controls)) {
      const bad = !!m && new RegExp("\\b" + name + "\\b", "i").test(m);
      c.classList.toggle("is-invalid", bad);
      if (bad) c.setAttribute("aria-invalid", "true");
      else c.removeAttribute("aria-invalid");
    }
  };

  const save = async () => {
    const body = {
      EpicKey: d.EpicKey, ProjectKey: noEpic ? project : d.ProjectKey || "", Kind: d.Kind || "", TicketKeys: d.TicketKeys || [], IssueTypeID: isEpic ? "" : type.value, Summary: summary.value,
      DescriptionMD: desc.value, Priority: prio.value, Size: size.value,
    };
    if (id) return api.put("/api/drafts/" + id, body);
    id = (await api.post("/api/drafts", body)).id;
  };
  const btn = (cls, ic, label, bid, fn) => {
    const b = el("button", { class: "btn btn--lg " + cls, attrs: { type: "button", id: bid } }, ic ? [icon(ic), text(label)] : [text(label)]);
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
  const tkeys = d.TicketKeys || [];
  const hintText = () => (isEpic ? "Creates the epic in " + d.ProjectKey + ", then adds " + tkeys.length + " tickets to it." : "Creates a new ticket in " + (noEpic ? project + " with no epic" : d.EpicKey) + ".");
  const hint = el("span", { class: "actions__hint", text: hintText() });
  const bar = el("div", { class: "formbar" }, [
    btn("", null, "Save", "draft-save", async () => {
      await save();
      toast("Draft saved", "draft");
      if (state.draftId === "new") set({ draftId: id });
      loadTickets().catch(() => {});
    }),
    btn("btn--primary", "push", "Push to JIRA", "draft-push", async () => {
      let left = 0;
      if (isEpic) {
        const open = new Set(state.noEpic.rows.filter((r) => r.DraftID == null || r.DraftID === 0).map((r) => r.Issue.Key));
        left = tkeys.filter((k) => !open.has(k)).length;
        let q = "Create this epic and add " + tkeys.length + " tickets to it?";
        if (left) q += " " + left + " of these tickets are no longer without an epic and will be left out.";
        if (!window.confirm(q)) return;
      }
      await save();
      const r = await api.post("/api/drafts/" + id + "/push");
      if (isEpic) {
        const res = r.result;
        let msg = "";
        let bad = !!r.warning;
        if (res) {
          const added = (res.added || []).length;
          const failed = Object.entries(res.failed || {});
          const dropped = Object.entries(res.dropped || {});
          for (const [k, m] of failed) attachErrors.set(k, m);
          for (const k of res.added || []) attachErrors.delete(k);
          msg = added + " of " + (added + failed.length + dropped.length) + " added";
          if (failed.length) msg += "; failed " + failed.map(([k, m]) => k + " (" + m + ")").join(", ");
          if (dropped.length) msg += "; skipped " + dropped.map(([k, m]) => k + " (" + m + ")").join(", ");
          bad = bad || failed.length > 0;
        }
        if (!res && !r.warning) msg = tkeys.length + " of " + tkeys.length + " added";
        toast("Created " + r.key + (msg ? ": " + msg : "") + (r.warning ? " (" + r.warning + ")" : ""), "draft", bad);
        set({ draftId: null, ticketKey: null, view: "epics", epicKey: r.key });
        loadEpics().catch(() => {});
        loadTickets().catch(() => {});
        return;
      }
      toast("Created " + r.key + (r.warning ? " (" + r.warning + ")" : ""), "draft");
      set({ draftId: null, ticketKey: r.key });
      loadTickets().catch(() => {});
    }),
    hint,
    el("span", { class: "formbar__sp" }),
    btn("btn--danger", "x", "Discard draft", "draft-discard", async () => {
      if (!window.confirm("Discard this draft?")) return;
      if (id) await api.del("/api/drafts/" + id);
      toast("", "draft");
      set({ draftId: null });
      loadTickets().catch(() => {});
    }),
  ]);

  const epicTickets = () => {
    const rows = new Map(state.noEpic.rows.filter((r) => r.Issue).map((r) => [r.Issue.Key, r.Issue.Summary]));
    const ul = el("ul", { class: "dlg__list" });
    for (const k of tkeys) ul.append(el("li", { class: "dlg__row" }, [el("span", { class: "key", text: k }), el("span", { class: "nrow__sum", text: rows.get(k) || "" })]));
    const write = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "draft-claude" } }, [icon("sparkle"), text("Write with Claude")]);
    write.addEventListener("click", async () => {
      write.disabled = true;
      showErr("");
      try {
        const r = await api.post("/api/noepic/epic-text", { keys: tkeys });
        summary.value = r.title || "";
        desc.value = r.description_md || "";
      } catch (e) {
        if (e.code !== "jira_auth") showErr(e.message);
      } finally {
        write.disabled = false;
      }
    });
    return el("div", { class: "field" }, [el("label", { class: "field__l", text: "Tickets (" + tkeys.length + ")" }), ul, el("div", {}, [write])]);
  };

  const head = el("div", { class: "dhead" }, [
    el("div", { class: "dhead__top" }, [
      icon("pencil", "ty"),
      el("span", { class: "chip chip--draft", text: "DRAFT" }),
      el("span", { class: "meta__l dhead__type", text: isEpic ? "New epic in" : "New ticket in" }),
      el("span", { class: "key key--accent", text: isEpic ? d.ProjectKey : noEpic ? project + " \u00b7 no epic" : d.EpicKey }),
    ]),
    el("h1", { class: "dtitle", text: d.Summary || (isEpic ? "New epic" : "Draft ticket") }),
    el("div", { class: "meta" }, [el("span", { class: "meta__i" }, [icon("sparkle", "ic--sm tone-accent"), text("Not in JIRA yet.")])]),
  ]);
  const p = clear(pane());
  p.classList.remove("is-empty");
  p.append(
    head,
    el("div", { class: "dbody" }, [
      err,
      el("div", { class: "draft-row draft-row--top" }, isEpic ? [field("d-sum", "Summary", summary)] : [field("d-type", "Type", type), field("d-sum", "Summary", summary)]),
      isEpic ? epicTickets() : null,
      projectSel ? field("d-proj", "Project", projectSel) : null,
      field("d-desc", "Description", desc, "Markdown \u00b7 converted to JIRA format on push"),
      el("div", { class: "draft-row draft-row--bottom" }, [field("d-pri", "Priority", prio), field("d-size", "Size", size)]),
      bar,
    ]),
  );
  if (projectSel)
    projectSel.addEventListener("change", () => {
      project = projectSel.value;
      hint.textContent = hintText();
    });
  if (!id) summary.focus();
}
