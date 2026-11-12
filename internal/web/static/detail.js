import { api } from "./api.js";
import { el, clear, icon, relTime, toast, proseNodes } from "./dom.js";
import { state, set, hooks } from "./state.js";
import { loadTickets, typeIcon, empty, initials, statBar } from "./tickets.js";
import { loadEpics, priorityPill, sizePill } from "./epics.js";
import { renderDraft } from "./drafts.js";
import { ACTIVE } from "./assess.js";
import { openSplit } from "./split.js";
import { loadNoEpic } from "./noepic.js";

const pane = () => document.getElementById("detail-pane");
let seq = 0;

const text = (t) => document.createTextNode(t);

// show swaps the detail pane's content; the empty state needs the pane itself to be a flex box.
function show(...nodes) {
  const p = clear(pane());
  p.classList.remove("is-empty");
  p.append(...nodes);
  return p;
}

function showEmpty(ic, title, msg) {
  const p = show(empty(ic, title, msg));
  p.classList.add("is-empty");
}

function failure(msg) {
  return el("div", { class: "dbody" }, [
    el("div", { class: "notice notice--lossy", attrs: { role: "alert" } }, [icon("alert-circle"), el("div", { class: "notice__body" }, [el("span", { text: msg })])]),
  ]);
}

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
    show(failure("Could not load " + key + ": " + e.message));
    return;
  }
  if (my !== seq) return;
  renderTicket(tv);
}

function statusPill(status, category) {
  if (!status) return null;
  const mod = category === "indeterminate" ? " status--prog" : category === "done" ? " status--done" : "";
  return el("span", { class: "status" + mod, text: status });
}

function openInJira(url) {
  if (typeof url !== "string" || !/^https?:\/\//.test(url)) return null;
  const a = el("a", { class: "btn btn--sm" }, [text("Open in JIRA"), icon("external")]);
  a.setAttribute("href", url);
  a.setAttribute("target", "_blank");
  a.setAttribute("rel", "noreferrer");
  return a;
}

function metaItem(label, ...nodes) {
  return el("span", { class: "meta__i" }, [el("span", { class: "meta__l", text: label }), ...nodes]);
}

function notSet() {
  return el("span", { class: "chip chip--flag" }, [icon("alert-circle"), text("not set")]);
}

function sectionHead(title, extra, ic) {
  const h = el("h2", { class: "h-sec" });
  if (ic) h.append(icon(ic, "ic--sm"));
  h.append(text(title));
  if (extra) h.append(el("span", { text: extra }));
  return h;
}

function epicAssessButton(e, label) {
  const b = el("button", { class: "btn btn--primary", attrs: { type: "button", id: "assess-epic" } }, [icon(assessing(e.Key) ? "spin" : "sparkle"), text(assessing(e.Key) ? "Assessing\u2026" : label)]);
  if (assessing(e.Key)) b.disabled = true;
  else b.addEventListener("click", () => hooks.assessEpic && hooks.assessEpic(e.Key));
  return b;
}

function renderOverview() {
  if (state.view === "attention") {
    showEmpty("file", "Select a ticket", "Pick one that needs attention.");
    return;
  }
  const ev = state.view === "noepic" ? null : state.epics.find((e) => e.Epic.Key === state.epicKey);
  if (!ev) {
    if (state.view === "noepic") showEmpty("file", "Select a ticket", "Its details and Claude\u2019s assessment appear here.");
    else showEmpty("epic", "Select an epic", "Its summary, health and tickets appear here.");
    return;
  }
  const orphan = ev.Epic.Key === "_orphans";
  const h = ev.Health || {};
  const unassessed = (h.Assessed || 0) === 0 && !ev.Assessment && !ev.Summary;
  const e = ev.Epic;
  const head = el("div", { class: "dhead" });
  if (orphan) {
    head.append(
      el("div", { class: "dhead__top" }, [icon("pencil", "ty"), el("span", { class: "chip chip--draft" }, [icon("pencil"), text("DRAFT")])]),
      el("h1", { class: "dtitle", text: "Orphaned drafts" }),
    );
  } else {
    head.append(
      el("div", { class: "dhead__top" }, [typeIcon("Epic"), el("span", { class: "key", text: e.Key }), el("span", { class: "meta__l dhead__type", text: "Epic" }), statusPill(e.Status, e.StatusCategory)]),
      el("h1", { class: "dtitle", text: e.Summary }),
    );
    const meta = el("div", { class: "meta" });
    if (e.Priority) meta.append(metaItem("Priority", priorityPill(e.Priority)));
    if (sizePill(e.Size)) meta.append(metaItem("Size", sizePill(e.Size)));
    meta.append(metaItem("Tickets", el("b", { class: "mono", text: String(h.Total || 0) })));
    const upd = relTime(e.Updated);
    if (upd) meta.append(metaItem("Updated", text(upd)));
    head.append(meta);
  }
  const body = el("div", { class: "dbody" });
  if (orphan) {
    body.append(el("p", { class: "none", text: "These drafts are not linked to an epic on the loaded board." }), sectionHead("Health"), healthCard(h));
  } else {
    const sd = ev.Standup;
    const standup = [sectionHead("Standup", sd ? "\u00b7 generated " + relTime(sd.CreatedAt) : "", "sparkle"), standupCard(e.Key, sd)];
    const stats = el("div", { class: "estats" });
    if (unassessed) {
      body.append(
        el("div", { class: "card assess-cta" }, [
          el("h3", { text: "Not assessed yet" }),
          el("p", { text: "Claude reads the epic and its " + (h.Total || 0) + (h.Total === 1 ? " ticket" : " tickets") + ", grades each one and writes a summary. Nothing is written to JIRA." }),
          epicAssessButton(e, "Assess"),
        ]),
        sectionHead("Health"),
        healthCard(h),
        ...standup,
        sectionHead("Stats"),
        stats,
      );
    } else {
      const actions = el("div", { class: "actions" }, [epicAssessButton(e, "Re-assess")]);
      if (h.Assessed > 0 && (h.Assessed < h.Total || h.Stale)) {
        const r = el("button", { class: "btn", attrs: { type: "button", id: "assess-resume" } }, [icon("refresh"), text("Resume (only missing/changed)")]);
        if (assessing(e.Key)) r.disabled = true;
        else r.addEventListener("click", () => hooks.assessEpic && hooks.assessEpic(e.Key, true));
        actions.append(r);
      }
      body.append(actions);
      const when = ev.Summary ? relTime(ev.Summary.CreatedAt) : "";
      body.append(sectionHead("Claude\u2019s summary", when ? "\u00b7 " + when : "", "sparkle"));
      if (ev.Summary && ev.Summary.Summary) {
        const prose = el("div", { class: "prose" });
        prose.append(...proseNodes(ev.Summary.Summary));
        body.append(prose);
      } else {
        body.append(el("p", { class: "none", text: "Not assessed yet" }));
      }
      body.append(sectionHead("Health"), healthCard(h), sectionHead("Epic description"), verdictCard(ev.Assessment, ev.Stale, e.Key, e.Key, false), ...standup, sectionHead("Stats"), stats);
    }
    fillStats(stats, e.Key);
  }
  show(head, body);
}

function statList(title, items) {
  return el("div", { class: "estats__blk" }, [el("h3", { class: "edit__sub", text: title }), ...items]);
}

function statsNodes(s) {
  const out = [];
  const bars = el("div", { class: "estats__bars" }, [statBar("Tickets", s.Counts, "", s.DonePending, s.DoneErr), statBar("Points", s.Points, " points", s.DonePending, s.DoneErr)]);
  if (s.Unsized > 0) bars.append(el("span", { class: "estats__line", text: s.Unsized + " unsized" }));
  out.push(bars);
  const stuck = (s.Stuck || []).map((t) => {
    const b = el("button", { class: "srow", attrs: { type: "button" } }, [
      el("span", { class: "key", text: t.Key }),
      el("span", { class: "srow__s", text: t.Summary }),
      el("span", { class: "srow__m", text: t.Days + "d in " + t.Status }),
      el("span", { class: "srow__m", text: t.Assignee || "" }),
    ]);
    b.addEventListener("click", () => set({ ticketKey: t.Key, draftId: null }));
    return b;
  });
  out.push(statList("Stuck (> 5 working days)", stuck.length ? stuck : [el("p", { class: "none", text: "Nothing stuck." })]));
  if (s.Blocked && s.Blocked.length) {
    out.push(statList("Blocked", s.Blocked.map((t) => el("div", { class: "srow srow--static" }, [el("span", { class: "key", text: t.Key }), el("span", { class: "srow__s", text: t.Summary }), el("span", { class: "srow__m", text: "by " + t.BlockedBy.join(", ") })]))));
  }
  if (s.ByAssignee && s.ByAssignee.length) {
    out.push(statList("In progress by person", s.ByAssignee.map((a) => el("div", { class: "srow srow--static" }, [el("span", { class: "srow__s", text: a.Name }), el("span", { class: "srow__m", text: String(a.InProgress) })]))));
  }
  const lines = [];
  lines.push(s.DonePending ? "Loading finished tickets\u2026" : s.DoneErr ? "Finished tickets unavailable." : s.CycleAvgDays == null ? "No finished tickets with history yet." : "Avg cycle time: " + s.CycleAvgDays.toFixed(1) + " working days (" + s.CycleN + " done)");
  if (s.OldestOpen) lines.push("Oldest open: " + s.OldestOpen.Key + " \u2014 " + s.OldestOpen.Days + " working days");
  out.push(el("div", { class: "estats__lines" }, lines.map((l) => el("p", { class: "estats__line", text: l }))));
  return out;
}

// refreshDetailStats reloads the open epic's stats box in place (done.changed).
export function refreshDetailStats() {
  const box = document.querySelector("#detail-pane .estats");
  if (box && box.isConnected && state.epicKey) {
    fillStats(box, state.epicKey);
  }
}

// fillStats loads the epic stats into box; a failure leaves one muted line.
async function fillStats(box, key) {
  const req = String((Number(box.dataset.req) || 0) + 1);
  box.dataset.req = req; // overlapping calls can resolve out of order: only the latest may render
  try {
    const s = await api.get("/api/epics/" + encodeURIComponent(key) + "/stats");
    if (!box.isConnected || state.epicKey !== key || box.dataset.req !== req) return;
    clear(box);
    box.append(...statsNodes(s));
  } catch (e) {
    console.warn("epic stats failed:", e.message);
    if (box.isConnected && box.dataset.req === req) clear(box).append(el("p", { class: "none", text: "Stats unavailable" }));
  }
}

function healthCard(h) {
  const total = h.Total || 0;
  const ready = Math.max(0, (h.Assessed || 0) - (h.NotReady || 0));
  const bad = h.NotReady || 0;
  const none = Math.max(0, total - (h.Assessed || 0));
  const bar = el("div", { class: "hov__bar", attrs: { role: "img", "aria-label": ready + " ready, " + bad + " not ready, " + none + " not assessed" } });
  for (const [cls, n] of [["s-ok", ready], ["s-bad", bad], ["s-none", none]]) {
    if (!n) continue;
    const seg = el("i", { class: cls });
    seg.style.flex = String(n);
    bar.append(seg);
  }
  const leg = (ic, color, n, label) => el("span", {}, [icon(ic, "ic--sm " + color), el("b", { text: String(n) }), text(" " + label)]);
  const legend = el("div", { class: "hov__legend" }, [
    leg("check-circle", "tone-ok", ready, "ready"),
    leg("x-circle", "tone-bad", bad, "not ready"),
    leg("circle", "tone-none", none, "not assessed"),
    h.Stale ? el("span", {}, [icon("clock", "ic--sm tone-warn"), text("changed since assessed")]) : null,
  ]);
  const stats = el("div", { class: "stats" }, [
    el("div", { class: "stat" }, [el("b", { text: String(total) }), el("span", { text: "Tickets" })]),
    el("div", { class: "stat" }, [el("b", { text: String(h.Flagged || 0) }), el("span", { text: "Flagged" })]),
  ]);
  return el("div", { class: "card hov" }, [bar, legend, stats]);
}

// Epic keys with a standup run in flight; cleared by the epic.standup event or a failed POST.
const standupPending = new Set();

// resetStandup forgets in-flight standups after an SSE reconnect, since the epic.standup event may have been dropped.
export function resetStandup() {
  standupPending.clear();
}

function standupCard(epicKey, sd) {
  const pending = standupPending.has(epicKey);
  const gen = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "standup-gen" } }, [icon(pending ? "spin" : "sparkle"), text(pending ? "Writing\u2026" : sd ? "Regenerate" : "Generate")]);
  gen.disabled = pending;
  gen.addEventListener("click", async () => {
    standupPending.add(epicKey);
    toast("", "standup");
    if (state.epicKey === epicKey && !state.ticketKey) renderDetail().catch(() => {});
    try {
      await api.post("/api/epics/" + encodeURIComponent(epicKey) + "/standup");
    } catch (e) {
      standupPending.delete(epicKey);
      if (e.code !== "jira_auth") toast(e.message, "standup", true);
      if (state.epicKey === epicKey && !state.ticketKey) renderDetail().catch(() => {});
    }
  });
  const actions = el("div", { class: "actions" }, [gen]);
  const card = el("div", { class: "card standup" });
  if (sd && sd.Text) {
    const copy = el("button", { class: "btn btn--sm", attrs: { type: "button", id: "standup-copy" } }, [icon("check"), text("Copy")]);
    copy.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(sd.Text);
        toast("Copied", "standup", false, 2000);
      } catch (_) {
        toast("Could not copy", "standup", true);
      }
    });
    actions.append(copy);
    const prose = el("div", { class: "prose standup__text" });
    prose.append(...proseNodes(sd.Text));
    card.append(prose);
  } else {
    card.append(el("p", { class: "none", text: "No standup yet" }));
  }
  card.append(actions);
  return card;
}

export function onDetailEvent(type, d) {
  if (type === "epic.standup" && d) {
    standupPending.delete(d.epic_key);
    if (d.error) toast(d.epic_key + ": standup failed. " + d.error, "standup", true);
    loadEpics()
      .then(() => {
        if (d.epic_key !== state.epicKey || state.ticketKey) return;
        if (state.draftId || document.querySelector("dialog[open]")) {
          // same guard as reload(): never rebuild an open editor or dialog; just unstick the button
          const gen = document.getElementById("standup-gen");
          if (gen) {
            gen.disabled = false;
            gen.replaceChildren(icon("sparkle"), text(state.epics.find((x) => x.Epic.Key === d.epic_key)?.Standup ? "Regenerate" : "Generate"));
          }
          return;
        }
        return renderDetail();
      })
      .catch(() => {});
  }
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


const CONTEXT = 2; // unchanged lines kept on each side of a change
const FOLD_OVER = 4; // runs longer than this are folded

// diffLine builds one .dl row. oldN / newN are line numbers or null.
function diffLine(l, oldN, newN) {
  const cls = l.Op === "+" ? " dl--add" : l.Op === "-" ? " dl--del" : "";
  const sign = l.Op === "+" ? "+" : l.Op === "-" ? "−" : "";
  return el("div", { class: "dl" + cls }, [
    el("span", { class: "n", text: oldN == null ? "" : String(oldN) }),
    el("span", { class: "n", text: newN == null ? "" : String(newN) }),
    el("span", { class: "s", text: sign }),
    el("span", { class: "t", text: l.Text }),
  ]);
}

function diffNode(lines) {
  let add = 0;
  let del = 0;
  let o = 0;
  let n = 0;
  const rows = lines.map((l) => {
    if (l.Op === "+") add++;
    else if (l.Op === "-") del++;
    const oldN = l.Op === "+" ? null : ++o;
    const newN = l.Op === "-" ? null : ++n;
    return { l, node: diffLine(l, oldN, newN) };
  });
  const box = el("div", { class: "diff" }, [
    el("div", { class: "diff__h" }, [el("span", { text: "description" }), el("span", { class: "add", text: "+" + add }), el("span", { class: "del", text: "−" + del })]),
  ]);
  const changed = add + del > 0;
  for (let i = 0; i < rows.length; ) {
    if (rows[i].l.Op !== "=") {
      box.append(rows[i++].node);
      continue;
    }
    let j = i;
    while (j < rows.length && rows[j].l.Op === "=") j++;
    const run = rows.slice(i, j);
    const keepHead = i === 0 ? 0 : CONTEXT;
    const keepTail = j === rows.length ? 0 : CONTEXT;
    if (!changed || run.length <= FOLD_OVER || run.length - keepHead - keepTail < 1) {
      for (const r of run) box.append(r.node);
    } else {
      const hidden = run.slice(keepHead, run.length - keepTail);
      for (const r of run.slice(0, keepHead)) box.append(r.node);
      const fold = el("div", { class: "dl--fold", attrs: { role: "button", tabindex: "0", "aria-expanded": "false" } }, [
        icon("chev-down", "ic--sm"),
        text(hidden.length + (hidden.length === 1 ? " unchanged line" : " unchanged lines")),
      ]);
      const expand = () => fold.replaceWith(...hidden.map((r) => r.node));
      fold.addEventListener("click", expand);
      fold.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          expand();
        }
      });
      box.append(fold);
      for (const r of run.slice(run.length - keepTail)) box.append(r.node);
    }
    i = j;
  }
  return box;
}

// fieldChange builds one fchg label/value pair of grid cells.
function fieldChange(name, oldNode, newNode) {
  return [
    el("span", { class: "fchg__l", text: name }),
    el("span", { class: "fchg__v" }, [oldNode, icon("chev-right", "arrow"), newNode]),
  ];
}

function editBox(tv) {
  const e = tv.Edit;
  const d = tv.Detail;
  const p = e.Proposed || {};
  const lossy = p.DescriptionMD != null && tv.Unsupported && tv.Unsupported.length;
  const changes = [];
  const cells = [];
  if (p.Summary != null) {
    changes.push("summary");
    cells.push(...fieldChange("Summary", el("span", { class: "old", text: d.Summary || "—" }), el("span", { class: "new", text: p.Summary })));
  }
  if (p.Priority != null) {
    changes.push("priority");
    const np = priorityPill(p.Priority);
    np.classList.add("is-new");
    cells.push(...fieldChange("Priority", d.Priority ? priorityPill(d.Priority) : notSet(), np));
  }
  if (p.Size != null) {
    changes.push("size");
    const ns = sizePill(p.Size) || el("span", { class: "pill pill--size", text: "—" });
    ns.classList.add("is-new");
    cells.push(...fieldChange("Size", sizePill(d.Size) || notSet(), ns));
  }
  const hasDiff = tv.EditDiff && tv.EditDiff.length;
  if (p.DescriptionMD != null) changes.push("description");

  const chip = el("span", { class: "chip chip--draft", text: "NOT PUSHED" });
  const meta = el("span", { class: "edit__meta", text: changes.join(" · ") });
  const head = el("div", { class: "edit__head" }, [
    el("span", { class: "edit__title" }, [icon("sparkle"), text("Proposed edit from Claude")]),
    chip,
  ]);
  if (tv.EditStale) head.append(el("span", { class: "chip chip--stale" }, [icon("clock"), text("ticket changed since")]));
  head.append(el("span", { class: "edit__sp" }), meta);

  const body = el("div", { class: "edit__body" });
  if (cells.length) body.append(el("div", {}, [el("h3", { class: "edit__sub", text: "Fields" }), el("div", { class: "fchg" }, cells)]));
  if (hasDiff) body.append(el("div", {}, [el("h3", { class: "edit__sub", text: "Description" }), diffNode(tv.EditDiff)]));

  if (staleSeen.has(d.Key)) {
    body.append(
      el("div", { class: "notice notice--stale", attrs: { role: "status" } }, [
        icon("clock"),
        el("div", { class: "notice__body" }, [el("span", {}, [el("b", { text: "Ticket changed in JIRA." }), text(" Review the description above, then press Push again.")])]),
      ]),
    );
  }
  if (lossy) {
    const chips = el("span", { class: "notice__chips" });
    for (const u of tv.Unsupported) chips.append(el("span", { class: "chip chip--bad chip--mono", text: u }));
    body.append(
      el("div", { class: "notice notice--lossy", attrs: { role: "alert" } }, [
        icon("alert"),
        el("div", { class: "notice__body" }, [
          el("span", {}, [el("b", { text: "Pushing this edit will remove content this tool can't edit:" }), text(" " + tv.Unsupported.join(", ") + ".")]),
          chips,
        ]),
      ]),
    );
  }
  const errMsg = el("span");
  const err = el("div", { class: "notice notice--lossy", attrs: { role: "alert" } }, [icon("alert-circle"), el("div", { class: "notice__body" }, [errMsg])]);
  err.hidden = true;
  body.append(err);

  const pushLabel = lossy ? "Push anyway" : "Push to JIRA";
  const push = el("button", { class: "btn btn--primary btn--lg", attrs: { type: "button", id: "edit-push" } }, [icon("push"), text(pushLabel)]);
  const disc = el("button", { class: "btn btn--danger", attrs: { type: "button", id: "edit-discard" } }, [icon("x"), text("Discard")]);
  const foot = el("div", { class: "edit__foot" }, [
    el("span", { class: "edit__note" }, [icon("push", "ic--sm"), el("span", {}, [el("b", { text: "Push writes this to " + d.Key + " in JIRA." }), text(" Nothing is sent until you press it.")])]),
    disc,
    push,
  ]);
  const box = el("div", { class: "edit", attrs: { role: "group", "aria-label": "Proposed edit to " + d.Key } }, [head, body, foot]);

  const setPushing = (on) => {
    box.classList.toggle("is-pushing", on);
    box.toggleAttribute("aria-busy", on);
    chip.textContent = on ? "PUSHING" : "NOT PUSHED";
    meta.textContent = on ? "Writing to JIRA…" : changes.join(" · ");
    push.replaceChildren(on ? icon("spin") : icon("push"), text(on ? "Pushing…" : pushLabel));
  };
  const run = (fn, pushing) => async () => {
    err.hidden = true;
    push.disabled = disc.disabled = true;
    if (pushing) setPushing(true);
    try {
      await fn();
    } catch (x) {
      if (x.code !== "jira_auth") {
        errMsg.textContent = x.message;
        err.hidden = false;
      }
    } finally {
      push.disabled = disc.disabled = false;
      if (pushing) setPushing(false);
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
      if (state.view === "noepic" || !d.ParentKey) loadNoEpic().catch(() => {});
    }
  }, true));
  disc.addEventListener("click", run(async () => {
    await api.del("/api/edits/" + encodeURIComponent(d.Key));
    staleSeen.delete(d.Key);
    await renderDetail();
    loadTickets().catch(() => {});
    loadEpics().catch(() => {});
  }, false));
  return box;
}

const CRITERIA = [["context", "Context"], ["acceptance_criteria", "Acceptance criteria"], ["clear_ask", "Clear ask"]];

// Assess progress of no-epic tickets is reported under the pseudo-epic "_noepic".
const assessing = (epicKey) => ACTIVE.has(state.assess.epics[epicKey || "_noepic"]?.state);

// inNoEpic reports whether `key` is a listed ticket without an epic (the No epic view's rows).
const inNoEpic = (key) => state.noEpic.rows.some((r) => !r.DraftID && r.Issue.Key === key);

// assessButton asks Claude to (re-)assess one issue; busy while its epic is being assessed.
function assessButton(label, ic, key, epicKey) {
  const on = assessing(epicKey);
  const b = el("button", { class: "btn btn--sm", attrs: { type: "button" } }, [on ? icon("spin") : icon(ic), text(on ? "Assessing\u2026" : label)]);
  if (on) b.disabled = true;
  else b.addEventListener("click", () => hooks.assessIssue && hooks.assessIssue(key));
  return b;
}

// splitButton opens the split dialog; only tickets under an epic can be split.
function splitButton(key, epicKey) {
  if (!epicKey && inNoEpic(key)) {
    const b = el("button", { class: "btn btn--sm", attrs: { type: "button" } }, [icon("sparkle"), text("Split\u2026")]);
    b.addEventListener("click", () => openSplit(key, ""));
    return b;
  }
  if (key === epicKey || !state.epics.some((e) => e.Epic.Key === epicKey)) return null; // an epic's own card, or a parent not on the board
  const b = el("button", { class: "btn btn--sm", attrs: { type: "button" } }, [icon("sparkle"), text("Split\u2026")]);
  b.addEventListener("click", () => openSplit(key, epicKey));
  return b;
}

// verdictCard shows an issue's verdict, or a neutral not-assessed card; null when nothing can be done.
function verdictCard(a, stale, key, epicKey, withActions = true) {
  if (!a) {
    if (!epicKey && !inNoEpic(key)) return null;
    return el("div", { class: "vcard" }, [
      el("div", { class: "vcard__head" }, [
        el("span", { class: "vcard__v" }, [icon("circle"), text("Not assessed")]),
        ...(withActions ? [el("span", { class: "vcard__when" }, [assessButton("Assess", "sparkle", key, epicKey), splitButton(key, epicKey)])] : []),
      ]),
    ]);
  }
  const ok = a.Verdict === "ready";
  const missing = a.Missing || [];
  const crit = el("span", { class: "crit" });
  for (const [k, label] of CRITERIA) {
    const bad = missing.includes(k);
    crit.append(el("span", { class: bad ? "n" : "y" }, [icon(bad ? "x" : "check", "ic--sm"), text(label)]));
  }
  const when = el("span", { class: "vcard__when" });
  const ago = relTime(a.AssessedAt);
  if (ago) when.append(text("assessed " + ago));
  if (stale) when.append(el("span", { class: "chip chip--stale" }, [icon("clock"), text("changed since assessed")]));
  if (withActions && (epicKey || inNoEpic(key))) when.append(assessButton("Re-assess", "refresh", key, epicKey), splitButton(key, epicKey) || "");
  const c = el("div", { class: "vcard " + (ok ? "vcard--ok" : "vcard--bad") }, [
    el("div", { class: "vcard__head" }, [
      el("span", { class: "vcard__v" }, [icon(ok ? "check-circle" : "x-circle"), text(ok ? "Ready" : "Not ready")]),
      crit,
      when,
    ]),
  ]);
  if (a.Reason) c.append(el("p", { class: "vcard__why", text: a.Reason }));
  return c;
}

let curTV = null;

function ticketVerdict(tv) {
  return verdictCard(tv.Assessment, tv.Stale, tv.Detail.Key, tv.Detail.ParentKey) || document.createDocumentFragment();
}

// openParentKey is the epic key of the open ticket, or "" when none is open.
export function openParentKey() {
  return state.ticketKey && curTV && curTV.Detail.Key === state.ticketKey ? curTV.Detail.ParentKey || "" : "";
}

// syncAssessUI refreshes assessment-dependent parts of the detail pane without rebuilding
// the ticket's edit box. With reload, the ticket's verdict is fetched again first.
export async function syncAssessUI(reload) {
  if (state.draftId) return;
  if (!state.ticketKey) {
    if (state.epicKey) renderOverview();
    return;
  }
  const key = state.ticketKey;
  if (reload) {
    try {
      const tv = await api.get("/api/tickets/" + encodeURIComponent(key));
      if (state.ticketKey !== key || state.draftId) return;
      curTV = tv;
    } catch (_) {
      return;
    }
  }
  const slot = document.getElementById("verdict-slot");
  if (slot && curTV && curTV.Detail.Key === key) slot.replaceChildren(ticketVerdict(curTV));
}

function renderTicket(tv) {
  const d = tv.Detail;
  const meta = el("div", { class: "meta" });
  meta.append(
    metaItem("Assignee", ...(d.Assignee ? [el("span", { class: "avatar", text: initials(d.Assignee), attrs: { "aria-hidden": "true" } }), text(d.Assignee)] : [text("unassigned")])),
  );
  if (d.Priority) meta.append(metaItem("Priority", priorityPill(d.Priority)));
  meta.append(metaItem("Size", sizePill(d.Size) || notSet()));
  if (d.ParentKey) meta.append(metaItem("Epic", el("span", { class: "key key--accent", text: d.ParentKey })));
  const top = el("div", { class: "dhead__top" }, [
    typeIcon(d.IssueType),
    el("span", { class: "key", text: d.Key }),
    el("span", { class: "meta__l dhead__type", text: d.IssueType }),
    statusPill(d.Status, d.StatusCategory),
    el("span", { class: "dhead__sp" }),
    openInJira(d.BrowseURL),
  ]);
  const head = el("div", { class: "dhead" }, [top, el("h1", { class: "dtitle", text: d.Summary }), meta]);

  const body = el("div", { class: "dbody" });
  curTV = tv;
  body.append(el("div", { attrs: { id: "verdict-slot" } }, [ticketVerdict(tv)]));
  body.append(sectionHead("Description"));
  const desc = el("div", { class: "html" });
  if (d.DescriptionHTML) desc.innerHTML = d.DescriptionHTML; // server-sanitized
  else desc.append(el("span", { class: "none", text: "No description." }));
  body.append(desc);
  if (tv.Edit) body.append(editBox(tv));

  if (d.Comments && d.Comments.length) {
    body.append(sectionHead("Comments", String(d.Comments.length)));
    for (const c of d.Comments) {
      const html = el("div", { class: "html" });
      html.innerHTML = c.HTML; // server-sanitized
      body.append(
        el("div", { class: "comment" }, [
          el("span", { class: "avatar", text: initials(c.Author), attrs: { "aria-hidden": "true" } }),
          el("div", { class: "comment__b" }, [el("div", { class: "comment__h" }, [el("b", { text: c.Author }), el("span", { text: relTime(c.Created) })]), html]),
        ]),
      );
    }
  }
  const rows = (items, rel) => {
    const box = el("div", { class: "links" });
    for (const it of items) box.append(el("div", { class: "lrow" }, [el("span", { class: "lrow__rel", text: rel(it) }), el("span", { class: "key", text: it.Key }), el("span", { class: "lrow__s", text: it.Summary })]));
    return box;
  };
  if (d.Links && d.Links.length) body.append(sectionHead("Links", String(d.Links.length)), rows(d.Links, (l) => l.Type + " (" + l.Direction + ")"));
  if (d.Subtasks && d.Subtasks.length) body.append(sectionHead("Subtasks", String(d.Subtasks.length)), rows(d.Subtasks, (s) => s.Status));
  show(head, body);
}
