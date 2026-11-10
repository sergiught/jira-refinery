import { api } from "./api.js";
import { el, clear, icon, toast } from "./dom.js";
import { effective, loadFolders, onFolders, openFolders, tilde } from "./folders.js";
import { state, hooks } from "./state.js";
import { applyDivider } from "./app.js";

const pane = () => document.getElementById("claude-pane");
const transcripts = new Map(); // selection -> [{kind: "user"|"text"|"tool"|"error", text}]
const running = new Set(); // selections with a chat in flight
let ui = null; // {ctx, dirs, log, input, reset, send}

export function currentSelection() {
  if (state.ticketKey) return { sel: "ticket:" + state.ticketKey, key: state.ticketKey };
  if (state.view === "epics" && state.epicKey && state.epicKey !== "_orphans") return { sel: "epic:" + state.epicKey, key: state.epicKey };
  return null;
}

function items(sel) {
  if (!transcripts.has(sel)) transcripts.set(sel, []);
  return transcripts.get(sel);
}

let refocusSel = null; // selection that sent last; its input is refocused once the reply finishes (disabling it dropped focus)

// titleOf returns the known summary for the selection, or "".
function titleOf(cur) {
  if (cur.sel.startsWith("epic:")) {
    const ev = state.epics.find((e) => e.Epic.Key === cur.key);
    return ev ? ev.Epic.Summary : "";
  }
  for (const g of state.groups) for (const r of g.Rows || []) if (r.Issue && r.Issue.Key === cur.key) return r.Issue.Summary;
  for (const a of state.attention) if (a.Row.Issue.Key === cur.key) return a.Row.Issue.Summary;
  for (const r of state.noEpic.rows) if (r.Issue && r.Issue.Key === cur.key) return r.Issue.Summary;
  return "";
}

const TOOL_ICONS = { Read: "file", Grep: "search", Glob: "search", propose_edit: "pencil", create_draft: "pencil" };

function toolNode(it, live) {
  const act = it.text === "propose_edit" || it.text === "create_draft";
  const cls = "tool" + (act ? " tool--act" : "") + (live ? " tool--run" : "");
  return el("div", { class: cls }, [icon(live ? "spin" : (Object.hasOwn(TOOL_ICONS, it.text) ? TOOL_ICONS[it.text] : "terminal")), el("b", { text: it.text })]);
}

function msgNode(it) {
  if (it.kind === "user") {
    return el("div", { class: "msg msg--me" }, [el("span", { class: "msg__who", text: "You" }), el("p", { class: "msg__t", text: it.text })]);
  }
  const m = el("div", { class: "msg msg--ai" }, [el("span", { class: "msg__who" }, [icon("sparkle"), document.createTextNode("Claude")])]);
  for (const para of it.text.split(/\n\s*\n/)) if (para.trim()) m.append(el("p", { class: "msg__t", text: para.trim() }));
  return m;
}

function itemNode(it, live) {
  if (it.kind === "tool") return toolNode(it, live);
  if (it.kind === "error") return el("div", { class: "chat__err", attrs: { role: "alert" } }, [icon("alert-circle"), el("div", { text: it.text })]);
  return msgNode(it);
}

function renderLog() {
  const cur = currentSelection();
  clear(ui.log);
  if (!cur) {
    ui.log.append(
      el("div", { class: "empty" }, [
        el("div", { class: "empty__ic" }, [icon("sparkle")]),
        el("h3", { text: "Select an epic or ticket" }),
        el("p", { text: "Pick something on the left to chat with Claude about it." }),
      ]),
    );
  } else {
    const list = items(cur.sel);
    const busy = running.has(cur.sel);
    if (!list.length && !busy) {
      ui.log.append(
        el("div", { class: "empty" }, [
          el("div", { class: "empty__ic" }, [icon("sparkle")]),
          el("h3", { text: "Ask about this " + (cur.sel.startsWith("epic:") ? "epic" : "ticket") }),
          el("p", { text: "Claude can read the code in your code folders and the tickets here. Nothing it proposes reaches JIRA until you push it." }),
          el("p", { class: "chat__try", text: cur.sel.startsWith("epic:") ? "Try \u201cDraft a ticket for \u2026\u201d or \u201cWhich tickets are missing acceptance criteria?\u201d" : "Try \u201cImprove the acceptance criteria\u201d or \u201cWhere in the code would this change go?\u201d" }),
        ]),
      );
    }
    list.forEach((it, i) => ui.log.append(itemNode(it, busy && i === list.length - 1)));
    if (busy) ui.log.append(el("div", { class: "thinking", attrs: { role: "status" } }, [el("span", { class: "dots", attrs: { "aria-hidden": "true" } }, [el("i"), el("i"), el("i")]), document.createTextNode("Claude working\u2026")]));
  }
  ui.log.scrollTop = ui.log.scrollHeight;
  syncLayout();
}

function renderControls() {
  const cur = currentSelection();
  clear(ui.ctx).append(icon("sparkle", "ic--sm tone-accent"));
  if (cur) {
    ui.ctx.append(document.createTextNode("Chatting about "), el("span", { class: "key", text: cur.key }));
    const t = titleOf(cur);
    if (t) ui.ctx.append(el("b", { text: t }));
  } else {
    ui.ctx.append(document.createTextNode("Claude"));
  }
  const busy = !cur || running.has(cur.sel);
  const wasDisabled = ui.input.disabled;
  ui.input.disabled = busy;
  ui.send.disabled = busy;
  ui.send.classList.toggle("is-disabled", busy);
  ui.reset.hidden = !cur;
  ui.input.placeholder = cur ? (running.has(cur.sel) ? "Claude is working\u2026" : "Message " + cur.key + "\u2026") : "";
  if (wasDisabled && !busy && cur && cur.sel === refocusSel) {
    refocusSel = null;
    ui.input.focus();
  }
}

function renderDirs() {
  clear(ui.dirs);
  const list = effective();
  if (!list.length) {
    const link = el("button", { class: "chat__link", attrs: { type: "button" }, text: "Add a folder" });
    link.addEventListener("click", openFolders);
    ui.dirs.append(icon("folder", "ic--sm tone-none"), el("span", { text: "No code folders: Claude sees JIRA only." }), link);
    return;
  }
  ui.dirs.append(icon("folder", "ic--sm tone-none"));
  for (const f of list) {
    const c = el("span", { class: "chip chip--flag chip--mono" + (f.ok ? "" : " chip--missing"), attrs: { title: f.path } }, [el("span", { class: "chat__dir", text: tilde(f.path) })]);
    if (!f.ok) c.append(el("i", { class: "chat__tag", text: "missing" }));
    if (f.kind === "chat") c.append(el("i", { class: "chat__tag", text: "this conversation" }));
    ui.dirs.append(c);
  }
  const edit = el("button", { class: "chat__link", attrs: { type: "button" }, text: "Edit" });
  edit.addEventListener("click", openFolders);
  ui.dirs.append(edit);
}

let shownSel = null;

// resetRunning forgets in-flight chats; called on SSE reconnect since a chat.done may have been lost.
export function resetRunning() {
  running.clear();
  if (ui) renderControls();
}

// syncLayout opens the chat pane when the selection has a transcript or the input has focus, else collapses it to the strip.
function syncLayout() {
  const cur = currentSelection();
  const right = document.getElementById("right-pane");
  const open = (cur ? items(cur.sel).length > 0 : false) || ui.input.value.trim() !== "" || pane().contains(document.activeElement);
  const was = right.classList.contains("right--chat-open");
  right.classList.toggle("right--chat-open", open);
  if (open && !was) applyDivider();
}

function render() {
  const cur = currentSelection();
  const sel = cur ? cur.sel : null;
  if (sel !== shownSel) {
    shownSel = sel;
    ui.input.value = "";
    loadFolders(sel || "");
  }
  renderControls();
  renderDirs();
  renderLog();
}

function append(sel, kind, text) {
  const list = items(sel);
  const last = list[list.length - 1];
  if (kind === "text" && last && last.kind === "text") last.text += "\n" + text;
  else list.push({ kind, text });
  const cur = currentSelection();
  if (cur && cur.sel === sel) renderLog();
}

async function send() {
  const cur = currentSelection();
  const message = ui.input.value.trim();
  if (!cur || !message || running.has(cur.sel)) return;
  const sel = cur.sel;
  ui.input.value = "";
  append(sel, "user", message);
  refocusSel = sel;
  running.add(sel);
  renderControls();
  renderLog(); // show the thinking line right away
  try {
    const r = await api.post("/api/chat", { selection: sel, message });
    if (r && r.rejected && r.rejected.length) {
      toast("Can\u2019t read " + r.rejected.map((x) => x.path + " (" + x.reason + ")").join(", "), "chat", true, 6000);
    }
    if (r && r.added && r.added.length) loadFolders();
  } catch (e) {
    if (e.status === 409) {
      append(sel, "error", "Claude is already working on this");
    } else {
      running.delete(sel);
      append(sel, "error", e.message);
    }
    renderControls();
  }
}

async function resetChat() {
  const cur = currentSelection();
  if (!cur) return;
  try {
    await api.post("/api/chat/reset", { selection: cur.sel });
  } catch (e) {
    append(cur.sel, "error", e.message);
    return;
  }
  transcripts.delete(cur.sel);
  renderLog();
  loadFolders();
  ui.reset.blur();
  syncLayout();
}

export function onChatEvent(type, d) {
  if (!d || !d.selection) return;
  if (type === "chat.event") {
    if (d.kind === "tool") append(d.selection, "tool", String(d.text || "").replace(/^mcp__refinery__/, ""));
    else append(d.selection, "text", String(d.text || ""));
  } else if (type === "chat.error") {
    running.delete(d.selection);
    append(d.selection, "error", d.message || "Claude failed");
    renderControls();
  } else if (type === "chat.done") {
    running.delete(d.selection);
    renderControls();
    const cur = currentSelection();
    if (cur && cur.sel === d.selection) renderLog(); // drop the thinking line
  }
}

export function initChat() {
  const ctx = el("div", { class: "chat__ctx" });
  const reset = el("button", { class: "btn btn--ghost btn--sm", attrs: { type: "button" } }, [icon("plus"), document.createTextNode("New conversation")]);
  reset.addEventListener("click", resetChat);
  const dirs = el("div", { class: "chat__dirs" });
  const log = el("div", { class: "chat__log" });
  const input = el("textarea", { class: "textarea", attrs: { "aria-label": "Message to Claude" } });
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      send();
    }
  });
  input.addEventListener("focus", syncLayout);
  input.addEventListener("blur", () => setTimeout(syncLayout, 0)); // re-check after focus settles; typed text or focus on Send/Reset keeps it open
  const sendBtn = el("button", { class: "btn btn--accent btn--sm", attrs: { type: "button" } }, [document.createTextNode("Send"), icon("enter")]);
  sendBtn.addEventListener("click", send);
  const kbd = (t) => el("span", { class: "kbd", text: t });
  clear(pane()).append(
    el("div", { class: "chat__head" }, [ctx, el("span", { class: "chat__sp" }), reset]),
    dirs,
    log,
    el("div", { class: "chat__in" }, [
      input,
      el("div", { class: "chat__bar" }, [kbd("Enter"), document.createTextNode("send"), kbd("Shift"), document.createTextNode("+"), kbd("Enter"), document.createTextNode("newline"), el("span", { class: "sp" }), sendBtn]),
    ]),
  );
  ui = { ctx, dirs, log, input, reset, send: sendBtn };
  hooks.onSelection = render;
  hooks.onData = renderControls; // titles arrive after the selection
  // "New ticket > Ask Claude to draft": start the message for the epic's chat and leave the rest to the user.
  hooks.draftWithClaude = (epicKey) => {
    const cur = currentSelection();
    if (!cur || cur.key !== epicKey || running.has(cur.sel)) return;
    if (!input.value.trim()) input.value = "Draft a new ticket under " + epicKey + ": ";
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  };
  onFolders(renderDirs);
  render();
}
