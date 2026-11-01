// Thin fetch wrapper. Errors carry the server's {error, code}.
export class ApiError extends Error {
  constructor(message, code, status) {
    super(message);
    this.code = code || "";
    this.status = status;
  }
}

const authListeners = [];
export function onAuthError(fn) {
  authListeners.push(fn);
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
    if (err.code === "jira_auth") authListeners.forEach((f) => f(err));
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
export function events(onEvent, types = defaultTypes) {
  const es = new EventSource("/api/events");
  for (const t of types) {
    es.addEventListener(t, (e) => {
      let d = null;
      try {
        d = JSON.parse(e.data);
      } catch (_) {
        /* ignore */
      }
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
