# Lore

Lore is a local knowledge and decision history store for people and coding agents. Capture meeting notes, email, documents, Slack threads, pull requests, and coding sessions; retrieve task context with exact evidence and decision lineage.

Lore runs independently of [Harness](https://github.com/beprajwal/harness). Harness can supply session text through an optional reader executable. Native hooks also connect Lore directly to Codex (`cx`), Claude Code (`cc`), and Antigravity (`agy`).

Lore distinguishes proposals, accepted decisions, implementation events, unresolved conflicts, and explicit replacements. A newer timestamp does not establish supersession. Records cite what a source reported; they are not independent verification that the report is true.

## Install

```sh
brew install --cask beprajwal/tap/lore
```

Or install the native macOS/Linux binary for Intel or ARM with mandatory checksum verification:

```sh
curl -fsSL https://raw.githubusercontent.com/beprajwal/lore/main/scripts/install.sh | sh
```

The default destination is `~/.local/bin`. Ensure that directory is on your shell PATH. Set `LORE_INSTALL_DIR` or `LORE_VERSION` on the installer process to choose a directory or published version. Archives and checksums come from GitHub releases. Skills and command templates are embedded in the executable.

Build from source with [Go 1.27.4](https://go.dev/dl/):

```sh
make build
./bin/lore --help
```

See [releases](docs/releases.md) for Release Please, GoReleaser, Homebrew, and recovery procedures.

## Start

```sh
lore init --workspace work
lore capture https://docs.google.com/document/d/DOCUMENT_ID/edit --workspace work --project architecture
lore process
lore context --workspace work --project architecture --task "Why did this design change?" --budget 3000
lore history RECORD_ID --workspace work --json
lore source RECORD_ID --workspace work --json
lore source RECORD_ID --workspace work --fetch --json
```

`LORE_HOME` or `--home` sets the private data root; the default is `~/lore`. A capture receipt means the request is durably queued. Use `status` to distinguish pending, failed, and published work. Failed jobs retain their input for retry; a failed read is never reported as learned knowledge.

`source` shows retained references and excerpts by default. `--fetch` explicitly retrieves the full original and reports whether its current revision matches retained evidence. A current fetch does not reconstruct an older mutable document. See [source inspection](docs/sources.md).

## Native providers

| Provider | Access | Sources |
| --- | --- | --- |
| Google | Existing authenticated `gws` CLI | Docs tabs/tables, email messages/threads, text and Word files; optional document comments/replies |
| GitHub | Existing authenticated `gh` CLI | Pull requests, discussion comments, reviews, review comments, pinned text files |
| Linear | Existing authenticated `linear` CLI, explicit workspace/account | Selected projects, issues, authored discussion, updates and supported history |
| Slack | Direct local OAuth/PKCE or authorized environment token | Selected channels and complete paginated threads |
| Granola | Authorized OAuth/MCP bridge | Selected meeting discovery, notes, and optional transcripts |
| Agents | Explicit repository-scoped native hooks | Actual user and assistant messages, with byte-range provenance |
| Other sources | Configured reader argv or forwarded text | Files, HTTP, artifacts, exports, original notes, Harness sessions |

No Slack bot or hosted Lore service is required. Access remains subject to the provider's account, plan, scopes, and rate limits. Lore never extracts credentials from app caches. Scope discovery explicitly rather than ingesting an entire accessible account.

Details: [Google](docs/google.md), [GitHub](docs/github.md), [Linear](docs/linear.md), [direct Slack setup](docs/slack.md), [provider contracts](docs/providers.md), [agents](docs/agents.md).

## Extraction and discovery

Configure `<LORE_HOME>/config.json` using absolute executable paths:

```json
{
  "extractor": ["/absolute/path/to/lore", "extract-codex"],
  "commandTimeoutMs": 360000,
  "pollIntervalMs": 10000,
  "maxAttempts": 3,
  "connectors": [
    {
      "id": "architecture-notes",
      "provider": "google",
      "workspace": "work",
      "project": "architecture",
      "options": {
        "driveQueries": ["trashed=false and name contains 'Architecture'"],
        "mailQueries": ["newer_than:7d subject:Architecture"],
        "maxPages": 20
      },
      "readerOptions": {"binary": "/absolute/path/to/gws", "includeComments": true},
      "baseline": true,
      "maxCaptures": 5,
      "intervalMs": 900000
    }
  ],
  "watches": []
}
```

The Codex extractor uses the model in the existing Codex configuration, or `LORE_CODEX_MODEL`, with existing authentication. It runs in an ephemeral directory with tools, web access, and Lore hooks disabled. Source text is sent to the configured model as data. `extract-ollama` remains available for an explicitly selected local model through `LORE_OLLAMA_MODEL`.

```sh
lore sync --baseline
lore daemon --once
lore daemon
lore status
lore doctor --json
```

`baseline: true` records the first metadata scan without importing existing history. Omit it or set it false for historical import. Later scans enqueue new or changed revisions, up to `maxCaptures` per connector; overflow stays durable. Failed or capped scans leave the previous checkpoint intact. Rate-limited connectors wait before scheduled retries. One provider outage does not block other sources or processing already-queued captures.

A connector's source scope and reader configuration are bound to its ID. Use a new ID when changing the query, account descriptor, workspace, project, or reader. Cadence and batch limits can change without replacing the ID. `sync --connector ID` forces a selected scan; `sync --baseline` initializes uninitialized connectors and does not reset existing history. Narrow a query or raise its explicit page bound when the provider reports incomplete results.

`watches` monitor explicit source resources: `{ "id":"design", "workspace":"work", "source":{"kind":"file","resource":"/absolute/design.md"} }`. A watch with `"kind":"directory"` (for example `{ "id":"inbox", "workspace":"work", "project":"notes", "source":{"kind":"directory","resource":"/absolute/inbox"} }`) captures every regular file directly inside the folder as a `file` source, once per content revision; it is not recursive and skips symlinks, hidden files and subdirectories. At most 100 new revisions are queued per daemon pass, and the rest follow on later passes. A missing or unreadable directory is shown as unavailable in `lore status`. Readers and custom discovery programs communicate through bounded JSON on stdin/stdout. A reader returns `{content,title?,revision?}`. A custom discovery program returns metadata-only `DiscoveredSource[]`; source-selected executable commands are ignored in favor of the configured reader. Programs are invoked as argv without a shell.

`service print` prints a macOS launchd definition for the native daemon. It does not install or start it. Set the service environment for authenticated provider CLIs, then install the definition through the machine's service manager. On Linux, run the same `lore --home PATH daemon` command through the preferred service manager.

## Agent hooks and commands

Install skills/commands and native lifecycle hooks:

```sh
lore install-agent --agent codex --dest "$HOME/.codex"
lore install-agent --agent claude --dest "$HOME/.claude"
lore install-agent --agent antigravity --dest "$HOME/.gemini/config"

lore agent install --agent codex --workspace work --root /absolute/workspace
lore agent install --agent claude --workspace work --root /absolute/workspace
lore agent install --agent antigravity --workspace work --root /absolute/workspace
```

Hooks retrieve context on start and queue newly completed conversation ranges on stop. They perform no inference in the agent process. Installation preserves unrelated settings and writes a private backup. Restart the agents and review any native hook trust prompts. `agent status` confirms configuration, not trust approval or actual hook execution.

Claude exposes `/lore:context`, `/lore:remember`, `/lore:capture`, `/lore:history`. Antigravity exposes `/lore-context`, `/lore-remember`, `/lore-capture`, `/lore-history`; Codex uses the `$lore` skill. OpenCode and Pi command assets are also available through `install-agent`.

## Remember an original note

When no durable external source exists, Lore owns the original text:

```sh
lore record --stdin <<'JSON'
{"workspace":"work","source":{"kind":"note","resource":"meeting:2026-12-04","content":"Mira accepted SQLite for this prototype.","retention":"original"},"records":[{"kind":"decision","title":"Prototype storage","body":"Use SQLite for this prototype.","decisionState":"accepted","decisionMaker":"Mira","acceptanceEvidence":"Mira accepted SQLite for this prototype.","evidence":[{"quote":"Mira accepted SQLite for this prototype."}]}]}
JSON
lore process
```

Supported knowledge kinds are decision, fact, constraint, question, action, and event. Accepted decisions require attributable acceptance and exact source evidence. `supports` adds evidence for the same claim; `supersedes` requires explicit replacement within matching scope; `revokes` requires attributable withdrawal. These operations are mutually exclusive. Conflicts remain visible rather than silently overwriting earlier knowledge.

## Retention and validation

Hosted and native external originals use reference retention: source metadata, revisions, derived knowledge, and bounded excerpts. Successfully published forwarded bodies are scrubbed from queue requests. Failed captures retain input for repair. Brain-owned notes preserve their original text. Protect the Lore home: it contains private evidence and queued inputs.

Context includes lifecycle labels, citations, access signals and backlog warnings. `--as-of` uses explicit effective dates, excludes unknown dates, and does not offer observation-time/as-known reconstruction. Source availability reflects the last observation or watch, not a fresh check on every context request. Granola transcript access and provider history limits depend on the connected account's plan. See provider docs for coverage boundaries.

`lore validate --workspace work` checks Lore's [OKF 0.3 producer profile](https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md). Format validity does not establish that a source or model claim is true.

```sh
make test
make check
go test -race ./...
```

## Wiki and queue inspection

`lore rebuild --workspace work` regenerates the readable workspace index, project pages, and relationship/source backlinks from canonical records. These views contain links and explicit lifecycle labels; they do not infer new agreements. They are rebuilt during publication and can be regenerated after deletion. Edit knowledge through capture/reconciliation rather than treating a generated view as an independent source.

```sh
lore jobs --state failed --limit 50
lore jobs JOB_ID
lore retry JOB_ID
```

Job inspection omits source bodies and extraction drafts. Listing returns a bounded page and an optional `next` cursor; pass that value with `--after` for the following page. Capture IDs, errors, attempts, timestamps, source references, and published record IDs remain visible for recovery.

See [knowledge lifecycle and retrieval](docs/knowledge.md) for changed-source review, attributed extraction corrections, and historical-view limits.
