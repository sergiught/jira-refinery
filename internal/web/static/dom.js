// el builds a DOM node. All text goes through textContent; never HTML.
export function el(tag, opts = {}, children = []) {
  const n = document.createElement(tag);
  if (opts.class) n.className = opts.class;
  if (opts.text != null) n.textContent = opts.text;
  if (opts.attrs) for (const [k, v] of Object.entries(opts.attrs)) n.setAttribute(k, v);
  for (const c of children) if (c) n.append(c);
  return n;
}

// icon builds a decorative CSS-mask icon: <i class="ic ic-NAME extra" aria-hidden="true">.
// With a label it becomes an informative image instead (used for ticket type icons).
export function icon(name, extra, label) {
  const i = document.createElement("i");
  i.className = "ic ic-" + name + (extra ? " " + extra : "");
  if (label) {
    i.setAttribute("role", "img");
    i.setAttribute("aria-label", label);
  } else {
    i.setAttribute("aria-hidden", "true");
  }
  return i;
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
export function toast(msg, owner, bad, ms) {
  const b = document.getElementById("toast");
  if (!b) return;
  if (!msg) {
    if (toastOwner !== owner) return;
    clearTimeout(toastTimer);
    b.hidden = true;
    document.getElementById("toast-msg").textContent = "";
    toastOwner = null;
    return;
  }
  toastOwner = owner;
  document.getElementById("toast-msg").textContent = msg;
  b.classList.toggle("toast--bad", !!bad);
  document.getElementById("toast-ic").className = "ic " + (bad ? "ic-alert-circle" : "ic-check-circle");
  b.hidden = false;
  clearTimeout(toastTimer);
  // Every toast cancels the previous timer, so an older one can never clear a newer message.
  if (!ms && owner === "draft") ms = 4000;
  if (ms) toastTimer = setTimeout(() => toast("", owner), ms);
}
