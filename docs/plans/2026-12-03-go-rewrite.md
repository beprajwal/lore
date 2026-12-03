# Lore Go rewrite implementation plan

Goal: replace the Bun/TypeScript implementation with a native Go binary while preserving the approved behavior, JSON command contracts, external reader/extractor contracts, existing OKF Markdown, and readable legacy queue state.

Architecture: module github.com/beprajwal/lore. internal/lore contains explicit public data types, knowledge store, operational SQLite runtime, source readers, extraction and bundle validation. internal/cli owns argument parsing and presentation. cmd/lore is a thin signal-aware executable. Agent assets are embedded in the binary so installation works after moving it. Pure-Go SQLite and YAML are the only direct runtime dependencies.

- [x] Generate legacy fixtures using the original implementation before removing it.
- [x] Port knowledge/OKF/history/context/validation with regression tests (core worker).
- [x] Port durable SQLite runtime, revision claims, retries, watches and legacy queue compatibility (runtime worker).
- [x] Port CLI, embedded skill/commands, native binary installer, docs and subprocess tests (interface worker).
- [x] Port bounded readers, command extraction, built-in Harness/Ollama adapters and service printing (coordinator).
- [x] Run independent spec and code review; resolve findings.
- [x] Verify Go tests, race detector, vet, build, cross-language fixtures and native binary workflow.
- [x] Remove obsolete TypeScript/Bun source, tests and dependencies after parity passes.
- [ ] Commit and integrate the verified rewrite in the local Lore repository. Preserve the existing remote.

Every worker writes focused failing tests before implementation, owns disjoint files, and uses the shared contracts in internal/lore/types.go. Meaningful behavior takes priority over matching old internal implementation details. API: NewKnowledgeStore(home) *KnowledgeStore; Init, Publish, List, History, Context, SetSourceAvailability return errors. NewRuntime(home) (*Runtime,error); Enqueue, Jobs, Status, Retry, Close plus ProcessOnce(ctx), Poll(ctx), Run(ctx). ResolveSource(ctx,input,config), ExtractRecords(ctx,request,source,config,existing), RunJSONCommand(ctx,argv,input,timeout,output). ValidationError distinguishes semantic rejection from IO failure. Context budget defaults to 2000 for zero-valued options. Records nil means automatic extraction; pointer to empty slice means source-only publication.
