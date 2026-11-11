# Security policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately at:

https://github.com/sergiught/jira-refinery/security/advisories/new

Include:

- the affected version (`refinery version`) and your platform;
- a description of the problem and its impact;
- steps to reproduce, or a proof of concept.

Never include real credentials, API tokens or your JIRA site URL in a report.

## Response

refinery is maintained by one person. I will respond on a best-effort basis, with no guaranteed timeline, and will credit you in the fix unless you prefer otherwise.

## Scope

The [security model](README.md#security-model) in the README describes what refinery protects: the local server, the per-run keys, and the limits on what the `claude` child can read.

In particular:

- Claude is denied files that commonly hold secrets inside the code folders you attach (such as `.env`, `*.pem`, `*.key`, `id_rsa*`, `.npmrc` and `.netrc`).
- The MCP tools only act on tickets of the current board and refuse to overwrite a pending edit.
- A Claude run is stopped after 15 minutes, and its whole process group is killed.
