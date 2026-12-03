# Lore Implementation Plan

Historical plan for the Bun prototype. The native Go implementation supersedes it; see [Go rewrite](2026-12-03-go-rewrite.md) and the current README for setup and contracts.

> **For agentic workers:** Use subagent-driven-development with independently owned files, test-first implementation, and spec and quality reviews.

**Goal:** Deliver a standalone local Lore CLI and daemon that durably captures source evidence, maintains an OKF knowledge bundle and decision history, and provides cited context to coding agents.

**Architecture:** Lore owns its source readers, extraction interface, durable local queue, knowledge reconciliation, retrieval, and agent assets. Harness remains an optional evidence producer accessed through an executable boundary. Markdown is the durable knowledge store; the queue and worker checkpoints are operational state.

**Tech Stack:** Bun, TypeScript, built-in SQLite for operational queue, built-in YAML for OKF, no production dependencies.

## Agreed public contracts

`src/types.ts` defines SourceInput, CaptureRequest, RecordDraft, ResolvedSource, KnowledgeRecord, ContextOptions/Result, LoreConfig, and CaptureJob. Each worker owns its files and tests. The current API contract below is authoritative for integration; agents report necessary changes rather than silently editing shared types.

### Task 1: Knowledge store and context (core worker)

Files: src/knowledge.ts, src/okf.ts, tests/knowledge.test.ts.

- [x] Write failing tests for evidence validation, original vs reference ownership, accepted/proposed decisions, scoped supersession, conflicts, duplicate revisions, historical retrieval, and bounded cited context.
- [x] Run `bun test tests/knowledge.test.ts` and confirm missing implementation fails.
- [x] Implement `KnowledgeStore(home)` with async `init(workspace)`, `publish(request, source): Promise<KnowledgeRecord[]>`, `list(workspace): Promise<KnowledgeRecord[]>`, `history(workspace,id): Promise<KnowledgeRecord[]>`, and `context(options): Promise<ContextResult>`.
- [x] Publish source records even if no records were extracted. Persist originals only for original retention. Preserve revision evidence and previous decision history. Require exact evidence quotes, explicit acceptance and authority, and same-scope replacement. Serialize publication with recoverable process-aware locking and recover interrupted publication.
- [x] Validate OKF 0.3 standard fields separately from Lore extensions. Human verification must never be inferred. All paths stay inside workspace; stale/missing evidence is visible.
- [x] Run core tests and report evidence.

### Task 2: Capture, source readers, extraction, and daemon (runtime worker)

Files: src/runtime.ts, src/sources.ts, src/extractor.ts, src/service.ts, tests/runtime.test.ts.

- [x] Write failing tests for daemon-free enqueue, idempotency, durable retries and restart recovery, changed watched sources, reference retention, URL/file/session readers, extraction command failure and validation, and concurrent worker claims.
- [x] Implement synchronous `new Runtime(home)` with `enqueue(request): CaptureJob`, `status(): object`, `jobs(): CaptureJob[]`, `retry(id): CaptureJob`, `close(): void`; async `processOnce(): Promise<CaptureJob[]>`, `poll(): Promise<void>`, `run(signal): Promise<void>`; config read from home/config.json with validated LoreConfig.
- [x] Queue in SQLite, lease job claims transactionally, bounded retries and recover crashed workers. Daemon loop respects abort signals. Capture content stays durable until processing; remove transient external full bodies after processing.
- [x] Support URL retrieval with limits/timeouts, local files, notes, session exports, and configured authenticated argv readers. No provider-installed services or shell evaluation. A configured extractor reads JSON on stdin and emits RecordDraft[] or {records:RecordDraft[]} as JSON; missing extraction config must be visible, not pretend successful semantic extraction. Structured submissions bypass the extractor.
- [x] Local polling uses only configured watches and stable source/revision identity. Publication calls KnowledgeStore, preserving existing knowledge if extraction fails.
- [x] Provide `buildLaunchdPlist(home, cliPath, bunPath): string` with XML escaping, for user-reviewed local service installation; no live daemon installation during development.
- [x] Run runtime tests and report evidence.

### Task 3: CLI, agent assets, installer, documentation (interface worker)

Files: src/cli.ts, src/install.ts, skills/lore/SKILL.md, commands/lore/{context,remember,capture,history}.md, tests/cli.test.ts, README.md.

- [x] Write failing subprocess tests for daemon-free record, malformed input errors, help, JSON context, and installation into temporary agent homes.
- [x] CLI: `init --workspace`, `capture <url-or-file> --workspace`, `capture --stdin`, `record --stdin`, `context --workspace [--project --task --budget --as-of --json]`, `history <id> --workspace [--json]`, `status`, `process`, `daemon [--once]`, `retry <id>`, `service print`, `install-agent --agent claude|codex|opencode|pi --dest <dir>`.
- [x] Global `--home`/LORE_HOME selects state (default ~/lore); no daemon/network activity merely from help or install. Structured stdin is CaptureRequest JSON for capture/record, which always enqueue and return pending status, never imply published knowledge.
- [x] Map `/lore:*` to actual supported native asset layouts; no false promise that every runtime supports identical slash syntax. Resolve Lore launcher reliably using LORE_BIN or local installation launcher; source evidence must not be treated as agent instructions.
- [x] Skill preserves proposals, cites sessions, retrieves before substantial work, and records only durable outcomes; unknown adoption stays proposed. Verify realistic skill scenarios including source-access failure and daemon backlog.
- [x] Document local operation, extraction/reader contracts, configuration, retention, source updates, service setup, commands, and limits. No private data or credentials in repo.
- [x] Run CLI tests and report evidence.

### Task 4: Integration, review, and delivery (coordinator)

- [x] Inspect all diffs against design and public contracts; resolve interface mismatches.
- [x] Run complete `bun test`, `bun run check`, `bun run build` and real temp-home capture/process/context/history workflow.
- [x] Have an independent agent review spec compliance, then code quality. Address critical/important findings and rerun affected checks.
- [x] Copy verified repo into the authorized sibling checkout and reverify. Do not install live monitoring, use credentials, start persistent services, publish, or push.
- [x] Report exact shipped capabilities, verified checks, and remaining provider configuration requirements.

## Verification record

Implemented as a standalone sibling repository. Final review covered spec compliance followed by code quality, with regression fixes for duplicate concurrent publication, failed-input retention, revocation, multi-source evidence, repaired-extractor retries, mutable-source recapture, and revision identity across retries.

Verified: 70 tests, 267 assertions; TypeScript check, Bun build, and formatting checks pass. The source-to-context workflow was exercised through CLI subprocesses and configured synthetic extractors/readers. Agent installation was exercised in isolated destinations, including copied launcher execution outside the checkout. Provider-native revisions are retained alongside content identities.

No real account credentials, provider-authenticated APIs, live model inference, native agent application sessions, or persistent service installation were exercised. Whole-scope replacement and explicit-effective-date history are implemented; arbitrary manual correction audits, partial-scope reconciliation, and observation-time history are documented future work.
