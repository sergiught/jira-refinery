import { api } from "./api.js";
import { el, clear } from "./dom.js";
import { state, hooks } from "./state.js";

const pane = () => document.getElementById("claude-pane");
const transcripts = new Map(); // selection -> [{kind: "user"|"text"|"tool"|"error", text}]
const running = new Set(); // selections with a chat in flight
let ui = null; // {label, log, input, reset}

export function currentSelection() {
  if (state.ticketKey) return { sel: "ticket:" + state.ticketKey, key: state.ticketKey };
  if (state.epicKey && state.epicKey !== "_orphans") return { sel: "epic:" + state.epicKey, key: state.epicKey };
  return null;
}

function items(sel) {
  if (!transcripts.has(sel)) transcripts.set(sel, []);
  return transcripts.get(sel);
}

function itemNode(it) {
  const cls = { user: "chat-user", text: "chat-text", tool: "chat-tool", error: "chat-error" }[it.kind];
  return el("div", { class: "chat-item " + cls, text: it.text });
}

function renderLog() {
  const cur = currentSelection();
  clear(ui.log);
  if (!cur) {
    ui.log.append(el("div", { class: "muted pad", text: "Select an epic or ticket to chat with Claude." }));
  } else {
    for (const it of items(cur.sel)) ui.log.append(itemNode(it));
  }
  ui.log.scrollTop = ui.log.scrollHeight;
}

function renderControls() {
  const cur = currentSelection();
  ui.label.textContent = cur ? "Claude · about " + cur.key : "Claude";
  const busy = !cur || running.has(cur.sel);
  const wasDisabled = ui.input.disabled;
  ui.input.disabled = busy;
  ui.reset.hidden = !cur;
  ui.input.placeholder = cur ? (running.has(cur.sel) ? "Claude is working…" : "Ask Claude (Enter to send, Shift+Enter for newline)") : "";
  if (wasDisabled && !busy && (document.activeElement === document.body || document.activeElement === ui.input)) ui.input.focus();
}

let shownSel = null;

// resetRunning forgets in-flight chats; called on SSE reconnect since a chat.done may have been lost.
export function resetRunning() {
  running.clear();
  if (ui) renderControls();
}

function render() {
  const cur = currentSelection();
  const sel = cur ? cur.sel : null;
  if (sel !== shownSel) {
    shownSel = sel;
    ui.input.value = "";
  }
  renderControls();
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
  running.add(sel);
  renderControls();
  try {
    await api.post("/api/chat", { selection: sel, message });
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
}

export function onChatEvent(type, d) {
  if (!d || !d.selection) return;
  if (type === "chat.event") {
    if (d.kind === "tool") append(d.selection, "tool", "→ " + String(d.text || "").replace(/^mcp__tljv__/, ""));
    else append(d.selection, "text", String(d.text || ""));
  } else if (type === "chat.error") {
    running.delete(d.selection);
    append(d.selection, "error", d.message || "Claude failed");
    renderControls();
  } else if (type === "chat.done") {
    running.delete(d.selection);
    renderControls();
  }
}

export function initChat() {
  const label = el("strong", { text: "Claude" });
  const reset = el("button", { text: "New conversation", class: "link", attrs: { type: "button" } });
  reset.addEventListener("click", resetChat);
  const log = el("div", { class: "chat-log" });
  const input = el("textarea", { attrs: { rows: "2", "aria-label": "Message to Claude" } });
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      send();
    }
  });
  clear(pane()).append(
    el("div", { class: "pane-head" }, [label, reset]),
    log,
    el("div", { class: "chat-input" }, [input]),
  );
  ui = { label, log, input, reset };
  hooks.onSelection = render;
  render();
}
