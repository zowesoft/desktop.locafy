# ADR-0027: Assistant providers, key storage and the daily limit

- **Status:** Accepted — decided by the operator on 2026-12-10
- **Date:** 2026-12-10
- **Depends on:** ADR-0004 (local data model), ADR-0022 (engine API, CLI and MCP)
- **Affects:** DESK-AGENT-001

## Context

DESK-AGENT-001 adds an assistant panel that answers questions about the machine
and acts through the same tool surface as the CLI and the MCP server. Three
choices decide its shape: which models it may talk to, where the owner's key
lives, and how much it may spend.

ADR-0004 already says plaintext secrets never go into SQLite and that a
credential store adapter is the place for them. None existed until this record.

## Decision

### Providers

Four providers are offered, and each is a client of the same streaming chat
interface:

- **Anthropic** — the Messages API.
- **OpenAI** — the chat completions API.
- **Google** — the Gemini `generateContent` API.
- **OpenAI-compatible** — any endpoint that speaks the OpenAI chat completions
  API, with a base URL the operator supplies (Ollama, LM Studio, vLLM, a
  gateway).

The provider, the model name and, for the compatible provider, the base URL are
settings. Every provider is called from the engine, never from the window, so
the key and the request never pass through the frontend.

### Keys live in the operating system's protected store

The key is written to the platform's own protected store and read only by the
engine:

- **Windows:** DPAPI, in the current user's scope, with the blob kept in
  `Locafy/secrets` and the file restricted to the user. The key cannot be read
  by another Windows account or moved to another machine.
- **macOS:** the login keychain, through `security add-generic-password`.
- **Linux:** the Secret Service, through `secret-tool`, when it is installed.

Nothing is written to SQLite, the log store, the frontend, or an export. If the
platform has no usable store, the assistant is disabled and says so; there is
no plaintext fallback, because a fallback would quietly undo the rule.

A key can be replaced or removed from the assistant's settings. Removing it
deletes the stored secret.

### The daily limit is a setting, with no fixed ceiling

`assistant.daily_limit` holds the number of requests allowed per local day.
Zero means no limit. The engine counts each completed request in
`assistant_usage`, keyed by the local date, so the count survives a restart;
when the limit is reached the assistant refuses with a message naming the limit
and when the day resets. A limit is a spending guard, not a billing system: it
counts requests rather than tokens, because a token count depends on the
provider and would be a guess.

### Answers stream

The answer arrives as it is produced: the engine reads the provider's
server-sent events and forwards each increment to the window as `assistant:delta`,
ending with `assistant:done`. A failure mid-stream ends the message with the
provider's own reason rather than a silent stop.

### Actions run by default

The assistant may call the write tools (create a project, add an application,
start and stop) without a second switch, because that is what the feature is
for. Every request carries `X-Locafy-Actor: assistant`, so each entry it causes
in the activity feed is attributed to it, and the panel shows the tools it used.
The engine's API accepts only `mcp` and `assistant` in that header, so a script
still cannot pass itself off as the assistant or the window (ADR-0022).

## Consequences

- An answer can be stopped while it runs: the provider request closes, the text
  that arrived stays in the panel, and the request is not counted against the
  daily limit.

- A private key exists only inside the operating system's protected store; a
  copy of `locafy.db` is not a copy of the key.
- Four providers mean four request shapes. They are kept behind one interface
  so a new one is a data entry plus a small client, not a new screen.
- A request-based limit undercounts a long conversation and overcounts a short
  one. That is stated in the settings text rather than hidden.
- Linux without `secret-tool` cannot use the assistant. That is a documented
  limit, not a silent downgrade.

## Deliberately deferred

- Token accounting and cost estimates per provider.
- A key shared across machines, which would need a sync decision.
- Showing a tool call while the model is still deciding; an action is shown in
  the panel when it runs, and the answer streams as it arrives.
- A per-project spend limit.
