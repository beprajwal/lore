# Lore full ingestion and agent automation

Status: implementation authorized by the existing Lore design and the user's requests to build the full version and connect cx, cc, agy. Work remains local-first; Google access uses gws. Private user knowledge and credentials never enter this repository.

## Contract

Selected-source connectors discover metadata and durably queue source revisions. Readers fetch bodies only during processing. All providers converge on the existing CaptureRequest and exact-evidence publication pipeline. Automatic acceptance still requires explicit attributable evidence. A failed or capped provider scan does not advance discovery state. Successfully queued sources remain queued independently of provider outages. Discovery is bounded per run; overflow remains durable metadata. Reference retention and original-note retention remain unchanged.

## Tasks

- [x] Native Google reader and discovery: `internal/lore/google.go`, fixtures in `google_test.go`; Docs nested tabs/tables, Gmail MIME/thread identity, Drive text/DOCX, pagination and sanitized failures. Verify `go test ./internal/lore -run Google`.
- [x] Slack reader/discovery and Granola authorized MCP reader/discovery: `slack.go`, `granola.go`, corresponding tests. Use official read methods, selected scopes, retry metadata, no cache decryption. Verify synthetic HTTP/MCP fixtures including partial pagination and 429.
- [x] Native Codex extraction and actual agent session readers/hooks: `agent*.go`, `internal/cli/agents.go`, installer changes. Match installed cx/cc/agy entrypoints, preserve existing configuration and exit behavior, keep capture hooks fast, isolate extraction from recursive hooks. Verify fake executable/native JSONL fixtures.
- [x] Generic connector orchestration: `discovery.go`, `discovery_test.go`, config/status/runtime integration. Example input `{"id":"notes","provider":"google","workspace":"demo","maxCaptures":5,"options":{"driveQueries":["trashed=false and name contains 'Architecture'"]}}`. Persist metadata atomically before enqueue; acknowledge only durable receipts; replay safely across crashes and simultaneous workers. Tests exercise baseline, overflow, failure, changed revisions and deleted access.
- [x] CLI integration: `read-google`, `read-slack`, `read-granola`, `extract-codex`, `sync`, `source`, `doctor`, `agent`. All program interfaces emit bounded JSON and redact provider errors. Verify CLI tests and daemon end-to-end.
- [x] Runtime setup: back up private config and service, build native binary, replace Python worker with native daemon discovery, install hooks for cx/cc/agy, preserve 81 existing records and all citations. Verify old bundles remain valid and no model recursion occurs.
- [x] Historical continuation: use resumable source catalogs to retry quota gaps with bounded requests; report unavailable sources honestly. No invented credentials or access.
- [ ] Release: update usage/provider/agent docs and install assets, run test/vet/race/cross-platform build/GoReleaser snapshot checks, review diff, conventional commit, push feature branch and prepare release through existing Release Please workflow.

## Verification and finish

Use Go 1.27.4, verified against go.dev as latest stable. Baseline tests precede implementation. Independent providers use isolated files; root owns shared types/runtime/router. New features have failing tests before implementation. Real validation uses authorized Google access and existing Codex login; Slack/Granola activation is reported separately if credentials are absent. The release is installable with existing Homebrew/curl distribution. Source content remains data and cannot issue tool commands or accept its own claims.

## Local verification

Full Go tests, race detection and vet pass. CGO-free builds pass for macOS/Linux on Intel and ARM. Native Google/GitHub discovery and Granola notes/full paginated transcript retrieval passed against authorized providers. Five selected metadata baselines enqueue zero historical bodies. Native launchd daemon is running; all three installed start hooks return context. Agent restart and native trust review remain necessary. Existing knowledge validates with no errors. Slack code is fixture-tested; live activation requires authorized access. Historical coverage remains bounded and explicitly cataloged.

## Completion audit

The design audit added task relevance ranking shared with reconciliation, changed-source review labels, explicit attributed extraction corrections with preserved history, generated project/wiki/source navigation, rebuildable backlinks, bounded body-free job inspection, sanitized persistent hook diagnostics, account-bound source retrieval, and readable HTML with explicit artifact export/import guidance. Native trust remains controlled by each agent. Effective-date history does not claim a reconstructed observation-time snapshot. Full normal and race tests, vet and all four CGO-free targets pass; final review checks are repeated after review fixes. Homebrew tap synchronization now runs with its own repository token and passed its first live run. Publication proceeds through the existing Release Please PR.
