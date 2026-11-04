import { api } from "./api.js";
import { el, icon, clear } from "./dom.js";

// Code folders: shared state (/api/folders), the header button, and the dialog.
let home = "";
let selection = "";
let data = { launch: "", board: [], chat: [] };
let loadSeq = 0;
const listeners = new Set();

export function onFolders(fn) {
  listeners.add(fn);
}

export function getFolders() {
  return data;
}

export function setHome(h) {
  home = h || "";
  renderHeader();
}

// tilde shows a path with the home prefix replaced by ~.
export function tilde(p) {
  if (home && p === home) return "~";
  if (home && p.startsWith(home + "/")) return "~" + p.slice(home.length);
  return p;
}

// effective lists every folder Claude can read, in order, with where it came from.
export function effective() {
  const out = [];
  const seen = new Set();
  const add = (path, kind) => {
    if (!path || seen.has(path)) return;
    seen.add(path);
    out.push({ path, kind });
  };
  add(data.launch, "launch");
  data.board.forEach((p) => add(p, "board"));
  data.chat.forEach((p) => add(p, "chat"));
  return out;
}

// loadFolders refetches the folder set. A selection argument switches the conversation first.
export async function loadFolders(sel) {
  if (sel !== undefined) selection = sel || "";
  const seq = ++loadSeq;
  try {
    const d = await api.get("/api/folders?selection=" + encodeURIComponent(selection));
    if (seq !== loadSeq) return;
    data = { launch: d.launch || "", board: d.board || [], chat: d.chat || [] };
  } catch (_) {
    return; // keep the last known set
  }
  renderHeader();
  if (dlg && dlg.open && view === "list") renderList();
  listeners.forEach((f) => f());
}

function renderHeader() {
  const n = document.getElementById("folders-count");
  if (n) n.textContent = String((data.launch ? 1 : 0) + data.board.length);
}

let dlg = null;
let view = "list";
let browse = null; // {path, allowed, reason, dirs, busy, error}

export function openFolders() {
  if (!dlg) return;
  view = "list";
  renderList();
  if (!dlg.open) dlg.showModal();
  focusFirst();
}

function focusFirst() {
  const t = dlg.querySelector("[data-first]") || dlg.querySelector("button");
  if (t) t.focus();
}

function head(title, sub) {
  const close = el("button", { class: "btn btn--ghost btn--icon btn--sm", attrs: { type: "button", "aria-label": "Close" } }, [icon("x")]);
  close.addEventListener("click", () => dlg.close());
  return el("div", { class: "dlg__head" }, [
    el("div", { class: "dlg__titles" }, [el("h2", { class: "dlg__title", text: title, attrs: { id: "folders-title" } }), sub ? el("p", { class: "dlg__sub", text: sub }) : null]),
    close,
  ]);
}

function row(path, tag, onRemove) {
  const r = el("li", { class: "dlg__row" }, [icon("folder", "tone-none"), el("span", { class: "dlg__path", text: tilde(path), attrs: { title: path } })]);
  if (tag) r.append(el("span", { class: "chip chip--flag", text: tag }));
  if (onRemove) {
    const x = el("button", { class: "btn btn--ghost btn--icon btn--sm", attrs: { type: "button", "aria-label": "Remove " + tilde(path) } }, [icon("x")]);
    x.addEventListener("click", onRemove);
    r.append(x);
  }
  return r;
}

async function removeFolder(path) {
  try {
    await api.del("/api/folders", { path });
  } catch (e) {
    setListError(e.message);
    return;
  }
  await loadFolders();
}

function setListError(msg) {
  const n = dlg.querySelector(".dlg__err");
  if (n) {
    n.textContent = msg || "";
    n.hidden = !msg;
  }
}

function renderList() {
  view = "list";
  const rows = [];
  if (data.launch) rows.push(row(data.launch, "this run"));
  data.board.forEach((p) => rows.push(row(p, "", () => removeFolder(p))));
  const chatOnly = data.chat.filter((p) => p !== data.launch && !data.board.includes(p));
  chatOnly.forEach((p) => rows.push(row(p, "this conversation")));
  const body = rows.length
    ? el("ul", { class: "dlg__list" }, rows)
    : el("p", { class: "dlg__none", text: "No code folders yet. Claude sees JIRA only." });
  const add = el("button", { class: "btn btn--accent", attrs: { type: "button", "data-first": "" } }, [icon("plus"), document.createTextNode("Add folder…")]);
  add.addEventListener("click", () => startBrowse(""));
  const done = el("button", { class: "btn", attrs: { type: "button" }, text: "Close" });
  done.addEventListener("click", () => dlg.close());
  clear(dlg).append(
    head("Code folders", "Claude can read code in these folders. Folders you add are saved for this board."),
    el("div", { class: "dlg__body" }, [body, el("p", { class: "dlg__error dlg__err", attrs: { role: "alert" }, text: "" })]),
    el("div", { class: "dlg__foot" }, [add, el("span", { class: "dlg__sp" }), done]),
  );
  setListError("");
}

function parentOf(p) {
  const i = p.lastIndexOf("/");
  return i <= 0 ? "/" : p.slice(0, i);
}

async function startBrowse(path) {
  view = "browse";
  browse = { path: path || home, allowed: false, reason: "", dirs: [], busy: true, error: "" };
  renderBrowse();
  await loadDir(path);
}

async function loadDir(path) {
  browse.busy = true;
  browse.error = "";
  renderBrowse();
  try {
    const d = await api.get("/api/fs/dirs" + (path ? "?path=" + encodeURIComponent(path) : ""));
    browse = { path: d.path, allowed: !!d.allowed, reason: d.reason || "", dirs: d.dirs || [], busy: false, error: "" };
  } catch (e) {
    browse.busy = false;
    browse.error = e.message;
  }
  renderBrowse();
  const t = dlg.querySelector(".dlg__dir") || dlg.querySelector("[data-first]");
  if (t) t.focus();
}

async function useFolder() {
  browse.busy = true;
  browse.error = "";
  renderBrowse();
  try {
    await api.post("/api/folders", { path: browse.path });
  } catch (e) {
    browse.busy = false;
    browse.error = e.message;
    renderBrowse();
    return;
  }
  await loadFolders();
  openFolders();
}

function crumbs() {
  const nav = el("nav", { class: "dlg__crumbs", attrs: { "aria-label": "Current folder" } });
  const link = (label, path, last) => {
    const b = el("button", { class: "dlg__crumb" + (last ? " is-cur" : ""), attrs: { type: "button" }, text: label });
    if (last) b.setAttribute("aria-current", "location");
    else b.addEventListener("click", () => loadDir(path));
    return b;
  };
  if (home && (browse.path === home || browse.path.startsWith(home + "/"))) {
    const segs = browse.path.slice(home.length).split("/").filter(Boolean);
    let acc = home;
    nav.append(link("~", home, !segs.length));
    segs.forEach((s, i) => {
      acc += "/" + s;
      nav.append(icon("chev-right", "ic--sm tone-none"), link(s, acc, i === segs.length - 1));
    });
  } else {
    nav.append(link(browse.path, browse.path, true));
  }
  return nav;
}

function renderBrowse() {
  const list = el("ul", { class: "dlg__list dlg__dirs" });
  browse.dirs.forEach((d, i) => {
    const b = el("button", { class: "dlg__dir", attrs: { type: "button" } }, [icon("folder", "tone-none"), el("span", { class: "dlg__path", text: d.name }), icon("chev-right", "ic--sm tone-none")]);
    b.addEventListener("click", () => loadDir(d.path));
    list.append(el("li", {}, [b]));
  });
  const empty = !browse.busy && !browse.error && !browse.dirs.length;
  const msg = browse.error || (!browse.busy && !browse.allowed ? browse.reason || "This folder can't be used" : "");
  const status = el("p", { class: "dlg__error", attrs: { role: "status" } }, msg ? [icon("alert-circle"), el("span", { text: msg })] : []);
  status.hidden = !msg;
  const atHome = !home || browse.path === home;
  const up = el("button", { class: "btn btn--ghost", attrs: { type: "button", "data-first": "" } }, [document.createTextNode("Up")]);
  up.disabled = atHome || browse.busy;
  up.addEventListener("click", () => loadDir(parentOf(browse.path)));
  const cancel = el("button", { class: "btn", attrs: { type: "button" }, text: "Cancel" });
  cancel.addEventListener("click", openFolders);
  const use = el("button", { class: "btn btn--primary", attrs: { type: "button" }, text: "Use folder" });
  use.disabled = browse.busy || !browse.allowed;
  use.addEventListener("click", useFolder);
  clear(dlg).append(
    head("Add a code folder", "Pick a folder inside your home folder."),
    el("div", { class: "dlg__body" }, [crumbs(), empty ? el("p", { class: "dlg__none", text: "No sub-folders here." }) : list, status]),
    el("div", { class: "dlg__foot" }, [up, el("span", { class: "dlg__sp" }), cancel, use]),
  );
}

export function initFolders() {
  dlg = document.getElementById("folders-dialog");
  document.getElementById("folders-btn").addEventListener("click", openFolders);
  dlg.addEventListener("click", (e) => {
    if (e.target === dlg) dlg.close();
  });
}
