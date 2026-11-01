// Thin fetch wrapper. Errors carry the server's {error, code}.
export class ApiError extends Error {
  constructor(message, code, status) {
    super(message);
    this.code = code || "";
    this.status = status;
    this.unsupported = [];
  }
}

const AUTH_MSG = "JIRA rejected the token — check ~/.config/tl-jira-view/config.yaml";

// showAuthBanner reveals the persistent auth banner. Called for jira_auth API errors and jira.auth_error events.
export function showAuthBanner() {
  const b = document.getElementById("auth-banner");
  if (!b) return;
  b.textContent = AUTH_MSG;
  b.hidden = false;
}

async function request(method, path, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetch(path, opts);
  let data = null;
  try {
    data = await resp.json();
  } catch (_) {
    /* empty or non-JSON body */
  }
  if (!resp.ok) {
    const err = new ApiError((data && data.error) || resp.statusText, data && data.code, resp.status);
    if (data && Array.isArray(data.unsupported)) err.unsupported = data.unsupported;
    if (err.code === "jira_auth") showAuthBanner();
    throw err;
  }
  return data;
}

export const api = {
  get: (p) => request("GET", p),
  post: (p, b) => request("POST", p, b === undefined ? {} : b),
  put: (p, b) => request("PUT", p, b),
  del: (p) => request("DELETE", p),
};

// events opens the SSE stream and calls onEvent(type, data) for every named event.
// onOpen fires on every (re)connect, since the hub can drop events while disconnected.
export function events(onEvent, onOpen) {
  const types = defaultTypes;
  const es = new EventSource("/api/events");
  if (onOpen) es.addEventListener("open", () => onOpen());
  for (const t of types) {
    es.addEventListener(t, (e) => {
      let d = null;
      try {
        d = JSON.parse(e.data);
      } catch (_) {
        /* ignore */
      }
      if (t === "jira.auth_error") showAuthBanner();
      onEvent(t, d);
    });
  }
  return es;
}

const defaultTypes = [
  "board.loaded", "jira.auth_error", "assess.progress", "assessment.saved", "epic.summary",
  "chat.event", "chat.error", "chat.done", "draft.created", "draft.updated", "draft.deleted",
  "draft.pushed", "edit.proposed", "edit.discarded", "edit.pushed",
];
