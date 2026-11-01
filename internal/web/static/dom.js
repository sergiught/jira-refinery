// el builds a DOM node. All text goes through textContent; never HTML.
export function el(tag, opts = {}, children = []) {
  const n = document.createElement(tag);
  if (opts.class) n.className = opts.class;
  if (opts.text != null) n.textContent = opts.text;
  if (opts.attrs) for (const [k, v] of Object.entries(opts.attrs)) n.setAttribute(k, v);
  for (const c of children) if (c) n.append(c);
  return n;
}

export function clear(n) {
  n.replaceChildren();
  return n;
}

export function relTime(iso) {
  const t = Date.parse(iso);
  if (!t) return "";
  const s = Math.max(0, (Date.now() - t) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + " min ago";
  if (s < 86400) return Math.floor(s / 3600) + " h ago";
  return Math.floor(s / 86400) + " d ago";
}

// toast shows a message in #toast tagged with its owner. toast("", owner) clears only a message that owner set,
// so one module cannot wipe another's message.
let toastOwner = null;
let toastTimer = null;
export function toast(msg, owner) {
  const b = document.getElementById("toast");
  if (!b) return;
  if (!msg) {
    if (toastOwner !== owner) return;
    b.hidden = true;
    b.textContent = "";
    toastOwner = null;
    return;
  }
  toastOwner = owner;
  b.textContent = msg;
  b.hidden = false;
  clearTimeout(toastTimer);
  if (owner === "draft") toastTimer = setTimeout(() => toast("", "draft"), 4000);
}
