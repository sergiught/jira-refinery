import { api, showAuthBanner } from "./api.js";
import { el, clear, icon, toast } from "./dom.js";
import { loadTickets } from "./tickets.js";
import { renderDetail } from "./detail.js";
import { state } from "./state.js";
import { sizePill } from "./epics.js";

let dlg = null;
let ctl = null; // AbortController of the in-flight split request
let created = false; // creation started, so the board needs a reload on close
let creating = false; // drafts are being written: the dialog cannot be dismissed

function ensure() {
  if (dlg) return dlg;
  dlg = document.getElementById("split-dialog");
  dlg.addEventListener("click", (e) => {
    if (e.target === dlg && !creating) dlg.close();
  });
  dlg.addEventListener("cancel", (e) => {
    if (creating) e.preventDefault();
  });
  dlg.addEventListener("close", () => {
    // Chrome lets a repeated Esc through despite preventDefault on cancel; keep the dialog up while writing.
    if (creating) {
      dlg.showModal();
      return;
    }
    if (ctl) ctl.abort();
    ctl = null;
    const reload = created;
    created = false;
    if (reload) loadTickets().catch(() => {});
    if (!state.draftId) renderDetail().catch(() => {});
  });
  return dlg;
}

function head(title, sub) {
  const close = el("button", { class: "btn btn--ghost btn--icon btn--sm", attrs: { type: "button", "aria-label": "Close" } }, [icon("x")]);
  close.addEventListener("click", () => dlg.close());
  return el("div", { class: "dlg__head" }, [
    el("div", { class: "dlg__titles" }, [el("h2", { class: "dlg__title", text: title, attrs: { id: "split-title" } }), sub ? el("p", { class: "dlg__sub", text: sub }) : null]),
    close,
  ]);
}

function loading(key) {
  const cancel = el("button", { class: "btn", attrs: { type: "button", "data-first": "" }, text: "Cancel" });
  cancel.addEventListener("click", () => dlg.close());
  clear(dlg).append(
    head("Split " + key),
    el("div", { class: "dlg__body" }, [el("p", { class: "split__wait", attrs: { role: "status" } }, [icon("spin"), el("span", { text: "Claude is proposing a split…" })])]),
    el("div", { class: "dlg__foot" }, [el("span", { class: "dlg__sp" }), cancel]),
  );
}

function failed(key, msg) {
  const close = el("button", { class: "btn", attrs: { type: "button", "data-first": "" }, text: "Close" });
  close.addEventListener("click", () => dlg.close());
  clear(dlg).append(
    head("Split " + key),
    el("div", { class: "dlg__body" }, [el("p", { class: "dlg__error", attrs: { role: "alert" } }, [icon("alert-circle"), el("span", { text: msg })])]),
    el("div", { class: "dlg__foot" }, [el("span", { class: "dlg__sp" }), close]),
  );
}

function result(key, parent, prop, issueTypeId, replacesDesc) {
  const rows = prop.pieces.map((p) => {
    const cb = el("input", { attrs: { type: "checkbox", checked: "" } });
    cb.checked = true;
    const sum = el("summary", { class: "split__sum" }, [el("span", { class: "split__t", text: p.summary })]);
    if (p.size) sum.append(sizePill(p.size));
    return { p, cb, node: el("li", { class: "split__piece" }, [el("label", { class: "split__pick" }, [cb]), el("details", { class: "split__d" }, [sum, el("pre", { class: "split__md", text: p.description_md })])]) };
  });
  const trim = el("input", { attrs: { type: "checkbox" } });
  trim.checked = true;
  const err = el("p", { class: "dlg__error", attrs: { role: "alert" } });
  const showErr = (m) => {
    clear(err);
    if (m) err.append(icon("alert-circle"), el("span", { text: m }));
  };
  const cancel = el("button", { class: "btn", attrs: { type: "button" }, text: "Cancel" });
  cancel.addEventListener("click", () => dlg.close());
  const lock = (on) => {
    creating = on;
    cancel.disabled = on;
    dlg.querySelector(".dlg__head button").disabled = on; // the head is built after this runs
  };
  let total = 0; // drafts created so far, across retries
  const go = el("button", { class: "btn btn--primary", attrs: { type: "button", "data-first": "" } });
  const picked = () => rows.filter((r) => r.cb.checked);
  const label = () => {
    const n = picked().length;
    go.textContent = "Create " + n + (n === 1 ? " draft" : " drafts");
    go.disabled = n === 0;
  };
  rows.forEach((r) => r.cb.addEventListener("change", label));
  label();
  go.addEventListener("click", async () => {
    go.disabled = true; // synchronously, so a second click cannot start another run
    lock(true);
    created = true;
    showErr("");
    const chosen = picked();
    let n = 0;
    try {
      for (const r of chosen) {
        await api.post("/api/drafts", { EpicKey: parent, ProjectKey: parent ? "" : key.slice(0, key.lastIndexOf("-")), Summary: r.p.summary, DescriptionMD: r.p.description_md, Size: r.p.size, IssueTypeID: issueTypeId, Priority: "" });
        n++;
        total++;
      }
    } catch (e) {
      if (n > 0) showErr("Created " + total + " draft" + (total === 1 ? "" : "s") + " so far: " + e.message);
      else showErr(e.message);
      chosen.splice(0, n).forEach((r) => (r.cb.checked = false, r.cb.disabled = true));
      lock(false);
      label();
      return;
    }
    let msg = "Created " + total + (total === 1 ? " draft" : " drafts");
    if (trim.checked) {
      try {
        await api.post("/api/edits/" + encodeURIComponent(key), { description_md: prop.trimmed_description_md });
        msg += " and a proposed edit";
      } catch (e) {
        showErr("Created " + total + (total === 1 ? " draft" : " drafts") + "; trim edit failed: " + e.message);
        lock(false);
        rows.forEach((r) => (r.cb.checked = false, r.cb.disabled = true));
        trim.disabled = true;
        label();
        return;
      }
    }
    lock(false);
    dlg.close();
    toast(msg, "split");
  });
  clear(dlg).append(
    head("Split " + key, prop.reason),
    el("div", { class: "dlg__body" }, [
      el("ul", { class: "split__list" }, rows.map((r) => r.node)),
      el("label", { class: "split__trim" }, [trim, el("span", { text: "Also propose trimming " + key + "’s description" })]),
      replacesDesc ? el("p", { class: "split__note", text: "Replaces your pending description edit." }) : null,
      err,
    ]),
    el("div", { class: "dlg__foot" }, [el("span", { class: "dlg__sp" }), cancel, go]),
  );
  go.focus();
}

// openSplit asks Claude to split ticket `key` (child of epic `parent`) and shows the proposal.
export async function openSplit(key, parent) {
  ensure();
  created = false;
  creating = false;
  if (ctl) ctl.abort();
  const mine = (ctl = new AbortController());
  loading(key);
  dlg.showModal();
  try {
    const resp = await fetch("/api/tickets/" + encodeURIComponent(key) + "/split", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
      signal: mine.signal,
    });
    let data = null;
    try {
      data = await resp.json();
    } catch (_) { /* non-JSON body */ }
    if (mine.signal.aborted) return;
    if (!resp.ok) {
      if (data && data.code === "jira_auth") showAuthBanner();
      throw new Error((data && data.error) || resp.statusText);
    }
    const [meta, tv] = await Promise.all([api.get("/api/meta"), api.get("/api/tickets/" + encodeURIComponent(key))]);
    if (mine.signal.aborted) return;
    const types = (meta && meta.issue_types) || [];
    const t = types.find((x) => x.Name === "Story") || types[0];
    result(key, parent, data, t ? t.ID : "", !!(tv && tv.Edit && tv.Edit.Proposed && tv.Edit.Proposed.DescriptionMD != null));
  } catch (e) {
    if (mine.signal.aborted) return;
    failed(key, e.message);
  } finally {
    if (ctl === mine) ctl = null;
  }
}
