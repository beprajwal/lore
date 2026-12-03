# Lore

Lore is a local knowledge and decision history store for people and coding agents. Capture meeting notes, exported conversations, documents, or coding sessions; retrieve scoped context with source quotes and decision lineage. Lore runs independently of [Harness](https://github.com/beprajwal/harness). Harness can supply session text through an optional reader executable.

This implementation has a durable local queue, file/HTTP/note/session-reader ingestion, pluggable extraction, Markdown knowledge records and generated views, task context, and a polling worker. The HTTP reader captures raw response text; it does not authenticate to Slack/Google Docs or parse their application pages into reliable conversations. Private Slack, email and Google Docs access requires your own authorized reader/export; submitting a URL does not add credentials or install a connector. Records are unverified observations. An explicitly accepted decision and an unverified observation are compatible: acceptance is what a cited source said, not an independent guarantee.

## Install

Release installation requires a published tagged GitHub release. Homebrew also requires the corresponding cask in the tap:

```sh
brew install --cask beprajwal/tap/lore
lore --version
```

For macOS or Linux on amd64/arm64, the shell installer selects the latest GitHub release, verifies the archive against its mandatory SHA256 entry in `checksums.txt`, and installs the native executable to `~/.local/bin` without sudo:

```sh
curl -fsSL https://raw.githubusercontent.com/beprajwal/lore/main/scripts/install.sh | sh
```

Select a release or destination through environment variables passed to the installer:

```sh
curl -fsSL https://raw.githubusercontent.com/beprajwal/lore/main/scripts/install.sh | \
  LORE_VERSION=v0.1.0 LORE_INSTALL_DIR="$HOME/.local/bin" sh
```

`LORE_VERSION` accepts a version with or without the `v` prefix; omit it for latest. Ensure the install directory is in `PATH`. Unsupported platforms, missing checksums or mismatched downloads fail before replacing an existing installation. Archives are named `lore_VERSION_OS_ARCH.tar.gz`. Releases contain a standalone executable with embedded skills and command templates; no checkout, Go installation or Bun runtime is required. Use `lore install-agent` afterward to stage the appropriate agent assets.

See [the release process](docs/releases.md) for version/changelog PRs, build verification, tap credentials and recovery.

## Run locally

Build with [Go 1.27.4](https://go.dev/dl/) (the latest stable release used for this rewrite). The resulting executable includes the agent assets and built-in adapter subcommands; running it requires no Go or Bun installation. From this checkout:

```sh
make build
./bin/lore --help
./bin/lore --home /tmp/lore-demo init --workspace demo
```

`LORE_HOME` sets the data root (default `~/lore`); `--home` overrides it. Names used for workspaces/projects must be safe single path components. Keep the home private: records contain evidence excerpts, source identifiers, and queue input. No network service is exposed by Lore.

A direct note can carry manually reviewed records without an extractor:

```sh
./bin/lore --home /tmp/lore-demo record --stdin <<'JSON'
{
  "workspace":"demo",
  "project":"api",
  "source":{
    "kind":"note",
    "resource":"meeting:2026-12-03",
    "content":"Mira accepted SQLite for the prototype.",
    "retention":"original"
  },
  "records":[{
    "kind":"decision",
    "title":"Prototype storage",
    "body":"Use SQLite for the prototype.",
    "decisionState":"accepted",
    "decisionMaker":"Mira",
    "acceptanceEvidence":"Mira accepted SQLite for the prototype.",
    "evidence":[{"quote":"Mira accepted SQLite for the prototype."}]
  }]
}
JSON
./bin/lore --home /tmp/lore-demo process
./bin/lore --home /tmp/lore-demo context --workspace demo --project api --task storage --budget 2000
```

`record --stdin` requires nonempty `records`. `capture --stdin` accepts the same JSON CaptureRequest with optional records; `capture <url-or-file> --workspace demo` queues extraction. New submissions return a **pending job receipt**, never a publication claim. Identical duplicate submissions return the existing job and its actual state (including done/failed); use `retry` for a failed existing job. `process` attempts queued work once. `status` exposes the backlog and failures; fix the cause and `retry <job-id>` to requeue a failure. The daemon resumes durable work after restarts. Failed private-source access is not learned knowledge.

## Migrating from the Bun prototype

Build the Go binary, then replace old Bun/TypeScript argv entries in `<LORE_HOME>/config.json`: use `["/absolute/path/to/lore","extract-ollama"]` for extraction and `["/absolute/path/to/lore","read-harness"]` for Harness sessions. Re-run `install-agent` into a staging destination to refresh agent assets and binary paths. Keep a backup of the existing Lore home before switching runtimes. Compatibility tests cover reading the Bun v0.1 Markdown bundle, preserving record IDs/lifecycle/additional evidence, and resuming a pending job from its SQLite queue; opening the queue adds Go runtime metadata as needed. Stop the old worker before switching and review your own data/configuration before relying on this fixture-tested compatibility. The Go CLI preserves the structured capture/record and context/history JSON contracts.

## Extraction and readers

Configure `<LORE_HOME>/config.json` with explicit argv arrays; programs are spawned without a shell. Environment variables are inherited. Reader/extractor commands must emit JSON only to stdout, use stderr for diagnostics, and exit nonzero on failure. Default command timeout is 30 seconds; source/output size is bounded to 2 MiB. No model is silently selected.

```json
{
  "extractor": [
    "/absolute/path/to/lore",
    "extract-ollama"
  ],
  "commandTimeoutMs": 30000,
  "pollIntervalMs": 60000,
  "maxAttempts": 3,
  "watches": []
}
```

No live LLM or external authenticated provider was exercised during validation. The optional Ollama example requires a reachable local Ollama API and an explicitly installed model selected through `LORE_OLLAMA_MODEL`; `LORE_OLLAMA_URL` defaults to `http://localhost:11434`. Select and install your model separately. Extraction sends source text to the configured program/model; consider that destination before processing private sources.

An extractor receives JSON `{request,source,existingRecords,instructions}` on stdin. `source` contains resolved `content`, source identity, revision, and timestamps; `request` includes workspace/project and source input without duplicated content. Return `RecordDraft[]` or `{records: RecordDraft[]}`. Each draft needs `kind`, `title`, `body`, and `evidence:[{quote,locator?}]`. Supported kinds are `decision`, `fact`, `constraint`, `question`, `action`, and `event`. Decision drafts can include `decisionState`, `decisionMaker`, `acceptanceEvidence`, `scope`, and `effectiveAt`. Exact evidence quotes are validated against source content. Automatic extractors cannot assign ids. Reconciliation links must target supplied existing record ids and include supporting source evidence; explicit accepted replacement evidence is required for supersession and explicit attributable withdrawal for revocation. `supports`, `supersedes` and `revokes` are mutually exclusive; supporting an existing proposal does not accept it. A proposal stays proposed; acceptance needs source evidence and an identified decision maker.

For a custom source, set a `reader` argv on its source kind (URL, session, file, or note). The reader receives source metadata including `{resource}` on stdin and returns `{content,title?,revision?}`; content is required. Provider-native `revision` is retained as `providerRevision` alongside the content hash used for deduplication. Readers handle their own authorized credentials. A reader can wrap an existing connector CLI without linking Lore to its SDK or database.

The optional Harness adapter reads a session via the public executable:

```json
{
  "workspace": "demo",
  "source": {
    "kind": "session",
    "resource": "harness://session/sess_example",
    "reader": [
      "/absolute/path/to/lore",
      "read-harness"
    ]
  }
}
```

Submit through `capture --stdin`. The adapter calls `UNIFIED_LOG_BIN` when set, otherwise `${HARNESS_HOME:-$HOME/harness}/bin/unified-log load-session --session <id>`. It never reads Harness SQLite. Extraction still requires configured extractor argv or explicit records.

## Retention, lineage and context

Brain-owned notes retain their original text. External files, URLs and sessions use reference retention: Lore keeps identifying metadata and evidence excerpts, rather than whole external originals. External sources cannot request original retention. Queued requests may include content; protect queue storage accordingly. Pending/failed captures retain supplied source bodies so a repaired extractor or publication can retry without losing the forwarded evidence; successfully published external source bodies are removed from queue requests. There is no automatic time-based expiry. A copied excerpt is evidence of what Lore observed, not a claim of continuing access to the original.

Use `context --workspace <name> [--project <name>] [--task <text>] [--budget <tokens>] [--as-of <ISO>] [--json]` and `history <record-id> --workspace <name> [--json]`. The budget uses an approximate token estimate. A historical context uses explicit effective dates and preserves lifecycle transitions. Records without effective dates are excluded from historical context. Missing effective dates and incomplete history leave temporal uncertainty; observation timestamps alone do not establish effectiveness. Sources, lifecycle labels and access warnings remain part of context. Availability reflects the last observation or configured watch poll; one-off context retrieval does not reauthenticate or recheck every external source. JSON context includes `processing` counts; omitted counts remain visible in text context. Pending/failed queue counts appear as context warnings and on stderr for history (leaving its JSON array parseable). Supersession requires explicit links; a newer conflicting statement does not automatically outrank an older decision. Structured drafts may set `supersedes:[id]` for an accepted explicit replacement, or `revokes:[id]` with `decisionState:"revoked"`, an identified `decisionMaker`, and exact attributable withdrawal in `acceptanceEvidence`. Targets must match workspace, project and scope. `supports:[id]` (exactly one existing record) adds source/evidence to that record only when kind, canonical body, project and scope agree; it does not accept a proposal or prove independent corroboration. More recorded sources is a provenance count, not an independence or truth score. `supports`, `supersedes` and `revokes` are mutually exclusive operations.

Version 0.1 does not implement automatic partial-scope replacement: split decisions into explicit scopes and replace within matching scopes. It also does not preserve arbitrary manual correction history or provide observation-time/as-known retrieval. `--as-of` uses explicit effective dates only and excludes unknown dates. No authenticated provider API or live LLM was tested. `history` returns lineage as JSON, with or without `--json`.

## Polling and services

`daemon` polls configured watches and processes the queue until SIGINT/SIGTERM. `daemon --once` polls and processes once. A watch is `{id,workspace,project?,source}` using the same SourceInput shape; unchanged revisions avoid new published records. Example config:

```json
{
  "extractor": ["/absolute/path/to/my-extractor"],
  "pollIntervalMs": 60000,
  "watches": [
    {
      "id": "architecture-notes",
      "workspace": "demo",
      "project": "api",
      "source": { "kind": "file", "resource": "/absolute/path/to/notes.md" }
    }
  ]
}
```

`service print` prints a macOS launchd plist that runs the worker. It does not write to LaunchAgents or enable a service. Initialize the Lore home first, review executable paths and environment requirements, and install the printed plist yourself if wanted. Extractor/model credentials or environment needed by launchd must be configured for that service environment.

## Agent installation

Install to an explicit staging directory first:

```sh
./bin/lore install-agent --agent claude --dest /tmp/lore-claude
/tmp/lore-claude/bin/lore --help
```

The installer rejects existing symlinks in paths it writes and refuses to overwrite the currently running executable. It writes only the selected destination. It copies its own standalone executable to `bin/lore` and installs the embedded portable `skills/lore/SKILL.md` and native templates. Executable replacement uses a temporary file and rename; installed agents do not depend on the original checkout. Re-running the installer refreshes Lore-owned files; use a dedicated destination or inspect staged output before merging into an existing agent home. `LORE_BIN` lets agents override the launcher.

| Agent    | Native mapping                                                          |
| -------- | ----------------------------------------------------------------------- |
| Claude   | `commands/lore/*.md`, e.g. `/lore:context`                              |
| OpenCode | Flat `commands/lore-*.md`, e.g. `/lore-context`                         |
| Pi       | `prompts/lore-*.md`, e.g. `/lore-context` prompt template               |
| Codex    | Portable `$lore` skill; no arbitrary slash-command registration assumed |
| Antigravity | Named `skills/lore-*/SKILL.md` skills, e.g. `/lore-context`         |

Each mapping covers context, remember, capture and history. Prompt files instruct the agent to run the CLI and preserve evidence/state; they do not add automatic hooks or grant access to external accounts. If your agent version uses a different config layout, merge the staged assets into its documented directories.

Antigravity uses current-format skills for `/lore-context`, `/lore-remember`, `/lore-capture`, and `/lore-history`, alongside the shared `/lore` skill. Stage them first:

```sh
lore install-agent --agent antigravity --dest /tmp/lore-antigravity
```

For project discovery, install into the project's `.agents` directory; for all projects, use `~/.gemini/config`. `--dest` is that configuration root, so it receives `skills/` and `bin/` directly:

```sh
# Run from the project root after reviewing the staged files.
lore install-agent --agent antigravity --dest "$PWD/.agents"
# Or use the global configuration root instead.
lore install-agent --agent antigravity --dest "$HOME/.gemini/config"
```

Supply workspace, task or source details with the slash command, such as `/lore-context workspace krane project api task storage`. The Antigravity CLI supports `/skills reload`; otherwise start a new conversation to refresh discovery. These paths and slash commands follow [Antigravity's current skill documentation](https://antigravity.google/docs/skills/); legacy workflow files are not installed.

## Development

```sh
make test
make check
make build
```

CLI tests use isolated temporary homes and subprocesses. The skill was reviewed against proposal/acceptance and unavailable-source/backlog scenarios: a suggestion remains proposed, enqueue reports pending, failed access remains visible, and stale source access is disclosed. Core validation and runtime tests check these invariants beyond prompt wording.

## Bundle validation

`lore validate --workspace krane` checks the stored bundle against Lore's producer profile for OKF **0.3**: frontmatter, lifecycle fields, provenance entries, timestamps, and claim citation IDs. It reports JSON errors and warnings and exits nonzero for errors. Unresolved internal links are warnings, as OKF permits not-yet-written concepts. Unknown extensions and concept types are accepted. This checks the format, not whether a model's claims are true. The format reference is the [OKF 0.3 specification](https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md).

Native installation layouts follow the documented conventions for [Claude Code](https://code.claude.com/docs/en/skills#how-a-skill-gets-its-command-name), [OpenCode](https://opencode.ai/docs/commands/), and [Pi prompt templates](https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/prompt-templates.md). Their live UIs were not exercised by the installer tests.
