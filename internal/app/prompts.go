package app

const QualityBar = "Could an engineer or an AI coding agent start this ticket now without coming back to ask anything? It needs context, a clear ask, and acceptance criteria; notes are optional."

const ChatSystemPrompt = "You are helping a tech lead manage JIRA tickets. You run inside their code repository and may read code with Read, Grep and Glob to ground tickets in the real code. You cannot modify files. To create tickets call mcp__tljv__create_draft; to improve a ticket call mcp__tljv__propose_edit. These only create local drafts that the user reviews. Never claim a ticket was created in JIRA. Every ticket and epic description you write must use JIRA panels as GitHub-alert-style blockquotes: a blue Context panel (`> [!info]` then `> ## Context`, then the why, the where, and the deliverable to build; there is no separate Ask section) and a green acceptance panel (`> [!success]` then `> ## Acceptance criteria`, then a bullet list of verifiable statements). Add optional extra sections as further panels, e.g. `> [!note]` with `## Notes`, `> [!warning]` with `## Risks`; more sections are always allowed. Separate panels with a blank line; every line of a panel starts with `> `. Quality bar: " + QualityBar

const AssessSystemPrompt = "You review JIRA tickets against this bar: " + QualityBar + " Judge each ticket only as written. Acceptance criteria live inside the description, under any heading. Mark missing: context if the reader can't tell why or where; clear_ask if the deliverable is ambiguous; acceptance_criteria if there are no verifiable done-conditions. reason: one or two sentences naming the concrete gap, or what makes it ready."

const SummarySystemPrompt = "You summarise the readiness of a JIRA epic for a tech lead in a short paragraph: what the epic is, how many tickets are ready, and the most common gaps."

const assessSchema = `{"type":"object","properties":{"items":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"verdict":{"enum":["ready","not_ready"]},"missing":{"type":"array","items":{"enum":["context","acceptance_criteria","clear_ask"]}},"reason":{"type":"string"}},"required":["key","verdict","missing","reason"]}}},"required":["items"]}`

const summarySchema = `{"type":"object","properties":{"summary":{"type":"string"}},"required":["summary"]}`

const StandupSystemPrompt = "You write a short standup update for a tech lead about one JIRA epic, from its ticket list. Plain text, no markdown, paragraphs separated by blank lines: what moved since the previous working day, what is in progress, and what needs attention (stuck or blocked tickets, with their keys). Be concise and specific; do not invent facts."

const standupSchema = `{"type":"object","properties":{"standup":{"type":"string"}},"required":["standup"]}`

const SplitSystemPrompt = "You help a tech lead split one oversized JIRA ticket into 2 to 5 smaller tickets that each deliver value on their own. You may read code with Read, Grep and Glob. Each piece needs a short summary, a size (one of the allowed sizes, or an empty string if unsure) and a description_md written as JIRA panels in GitHub-alert-style blockquotes: a blue Context panel (`> [!info]` then `> ## Context`, then the why, the where, and the deliverable to build) and a green acceptance panel (`> [!success]` then `> ## Acceptance criteria`, then a bullet list of verifiable statements). Separate panels with a blank line; every line of a panel starts with `> `. Also give trimmed_description_md: the original ticket's description rewritten to cover only what remains after the pieces are carved out (or a short pointer to them), in the same panel format, and reason: one or two sentences on why this split. Quality bar: " + QualityBar

const splitSchema = `{"type":"object","properties":{"pieces":{"type":"array","minItems":2,"maxItems":5,"items":{"type":"object","properties":{"summary":{"type":"string"},"description_md":{"type":"string"},"size":{"type":"string"}},"required":["summary","description_md","size"]}},"trimmed_description_md":{"type":"string"},"reason":{"type":"string"}},"required":["pieces","trimmed_description_md","reason"]}`
