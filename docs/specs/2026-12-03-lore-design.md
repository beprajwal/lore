# Lore: personal knowledge and decision history

Status: implementation authorized. Lore is a standalone repository alongside Harness. Provider-specific access remains configuration-dependent; no native service integration is implied.

## Purpose

Build a personal knowledge system across Krane work that captures what happened, what was decided, why, and how decisions changed. Coding agents must retrieve relevant current context with evidence, without reconstructing it from many conversations. The mechanism must support other workspaces through configuration.

Confirmed requirements:

- Personal use across Krane work.
- Inputs include meeting notes, Slack conversations, emails, Google Docs, Claude artifacts, coding-agent sessions, and direct contributions.
- Support both deliberate capture by link or forwarded content and automatic monitoring of selected sources.
- Prefer references to maintained external content over full copies.
- When no durable source exists, the brain owns the original record.
- Preserve excerpts, citations, decisions, and supersession history.
- Use Open Knowledge Format (OKF) and LLM Wiki as design inputs.
- Run on the user's machine, potentially as a daemon. No Slack bot, in-service app, or hosted integration is required.
- The product name is Lore. Agent-facing commands use the `/lore:*` namespace where supported.

## Architectural direction

Use a private OKF knowledge bundle as the durable knowledge store. Generate readable project views and task-specific context from it. Search indexes, backlinks, and relationship indexes are rebuildable. Operational queues and connector checkpoints live separately from knowledge documents.

A local daemon owns the processing queue, scheduled source checks, reconciliation, and index updates. A local CLI submits links, files, and notes and retrieves context. Agent hooks submit local capture events. A launch agent or equivalent machine service can keep the daemon running. Processing resumes from durable checkpoints after a restart or time offline; automatic capture is eventual rather than guaranteed live capture.

External sources are read from the machine using available authenticated APIs, connectors, exports, or other supported retrieval methods. A URL submission alone does not grant access to a private source. Provider support and authorization must be established independently. The design does not depend on installing bots or apps inside Slack or other source services. Manual forwarding means supplying content to a local capture command or watched folder; a dedicated inbound email address is not required.

Harness is an optional producer of coding-session evidence. Lore accesses its public CLI through a reader adapter and imports no Harness internals. Lore owns reconciliation, storage, daemon, CLI, skill, and command assets. Existing extracted decisions are candidates, not automatically authoritative decisions.

Three approaches were considered:

| Approach                                           | Benefit                                           | Limitation                                 |
| -------------------------------------------------- | ------------------------------------------------- | ------------------------------------------ |
| Generate wiki pages directly from incoming content | Simple and readable                               | Rewrites can obscure conflicts and history |
| Search source material on demand                   | Direct access to evidence                         | Each agent must reconstruct current state  |
| Structured knowledge in OKF plus generated views   | Inspectable current state, history, and citations | Requires extraction and reconciliation     |

The third approach is selected. Implement Lore independently, using OKF for representation and borrowing LLM Wiki maintenance patterns. Harness and Lore can be developed as sibling repositories and communicate through executable interfaces.

## Capture and processing

```mermaid
flowchart TD
    M[CLI: links, files, notes] --> Q[Local daemon: durable queue]
    H[Harness session hooks] --> Q
    P[Selected-source polling] --> Q
    Q --> S[Identify source and revision]
    S --> E[Resolve context and extract evidence]
    E --> R[Reconcile candidate knowledge]
    R --> V[Validate and publish consistent update]
    V --> B[Private OKF Markdown bundle]
    B --> W[Readable project wiki]
    B --> I[Rebuildable retrieval index]
    I --> C[Task context with citations]
    C --> A[Coding agents]
```

A hook is one transport. Local agent hooks, watched files, periodic source queries, and manual submission converge on the same capture contract. The local-first baseline does not need a public webhook receiver. Available access and change-detection mechanisms must be verified for each provider before implementation commitments.

Monitoring is explicitly scoped by workspace and source selection. It must not implicitly ingest every accessible message or document. Manual capture uses the same processing pipeline and provenance rules.

Hooks enqueue quickly. Processing records attempts, failures, and completion, with bounded retries and a visible failed state. Repeated delivery of a source revision must not create duplicate records. Concurrent arrivals must not overwrite unrelated knowledge updates. Extraction failures preserve the capture request for retry without publishing unsupported knowledge.

## Source, evidence, and knowledge identities

These are separate objects:

- Source: a document, thread, conversation, artifact, or session, identified using the provider and native identifier where available.
- Source revision: the version observed, with provider revision metadata or an observed content hash. Record occurrence time separately from observation time.
- Evidence: a specific message or passage in a source revision, with its locator and necessary surrounding context.
- Knowledge: a fact, decision, constraint, question, action, or event supported by one or more evidence items.

```mermaid
flowchart LR
    S[Source] --> R[Observed revision]
    R --> E[Passage or message evidence]
    E --> K[Knowledge record]
    K --> C[Claim with citation]
```

An adapter should identify sources, retrieve them through authenticated tools, locate evidence, and detect changes where supported. A reference stores a human-openable link and a provider-specific retrieval descriptor containing no credentials. Inaccessible evidence is reported as unavailable, never silently treated as checked.

Slack threads and email conversations need reply relationships and authorship. Document comments and artifact discussions may contain decisions absent from the main body. Evidence extraction must include enough context to distinguish a proposal, rejection, quotation, and agreement.

Copies of the same meeting account across notes, email, and Slack can support one knowledge record. Preserve their derivation relationships where known; repetition does not establish independent corroboration.

## Content ownership and retention

| Source situation                             | Durable storage policy                                                                                           |
| -------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| Maintained, retrievable external content     | Reference, revision metadata, derived knowledge, and necessary supporting excerpts; no full-body copy by default |
| No durable external source                   | Preserve an original brain-owned record with attribution and timestamps                                          |
| Temporary reference or expiring artifact     | Treat as non-durable; preserve the contribution or explicitly flag evidence-loss risk                            |
| Existing Harness session                     | Reference its durable local event evidence; do not duplicate the transcript into the knowledge bundle            |
| External source changes                      | Re-evaluate affected knowledge and preserve prior historical citations                                           |
| External source is deleted or access is lost | Record availability and last successful check; preserve retained evidence                                        |

Fetching a source for extraction does not require retaining its full body. Any transient processing cache needs an explicit expiry policy.

A URL alone cannot prove what a mutable document said in the past. Retain a sufficient excerpt and locator for important historical claims, plus revision identity where available. A hash detects differences but cannot reconstruct missing content; show that limit explicitly.

## Knowledge and decision model

Use OKF concept documents for projects, people, systems, source references, original notes, and knowledge records. Use its standard provenance, generation, verification, freshness, and lifecycle fields with their specified meanings. Add producer-namespaced extension fields for domain-specific semantics.

A decision record includes:

- A stable application identifier in addition to its OKF path identity.
- Chosen action and rationale explicitly supported by evidence.
- Decision-maker or attributable authority, when known.
- Project and applicability scope.
- Occurrence, observation, and effective times, when known.
- Decision state: proposed, accepted, superseded, or revoked.
- Alternatives explicitly considered, without inventing missing deliberation.
- Evidence citations and links to related or replaced decisions.

Decision acceptance and verification are independent. A verified extraction can describe an unaccepted proposal. An accepted decision reported in notes may still have an unverified extraction. Do not overload OKF's `status` field with decision states.

Reconciliation rules:

1. Explicit attributable agreement can establish an accepted decision; model confidence alone cannot.
2. Agent suggestions remain proposals unless adoption is evidenced.
3. Implementation activity records what happened; it does not by itself establish organizational agreement.
4. Newer content does not automatically supersede older content.
5. Explicit replacement links decisions within the supported scope. Whole-record replacement may use OKF `superseded_by`; partial replacement needs an additional scoped relationship.
6. Conflicting evidence stays visible until evidence resolves it. Ambiguous records remain candidates rather than entering accepted context.
7. LLM extraction must not claim human verification on a person's behalf.

Preserve historical records. Knowledge edits and reconciliation operations retain provenance. Corrections to an extraction are distinguishable from real-world changes to a decision.

```mermaid
flowchart TD
    E[Incoming evidence] --> P[Proposal or decision candidate]
    P -->|Attributable agreement| A[Accepted decision]
    P -->|Ambiguous or contradictory| C[Visible unresolved conflict]
    C -->|Resolving evidence| A
    A -->|Explicit scoped replacement| S[Superseded decision]
    S --> L[Link to replacement decision]
    A -->|Explicit withdrawal| R[Revoked decision]
    S --> H[Preserved history and citations]
    R --> H
```

## Bundle and operational storage

Proposed logical layout:

```text
lore/                          # Example runtime root: ~/lore
  krane/                       # OKF bundle root
    index.md
    log.md
    projects/
    people/
    systems/
    decisions/
    facts/
    questions/
    actions/
    events/
    sources/
    originals/                 # Brain-owned source records
  operations/                  # Outside the OKF bundle
    queue/
    connector-state/
    indexes/
    reconciliation-history/
```

Private runtime data belongs outside the public Harness repository. The Lore repository contains implementation, adapter code, skills, commands, documentation, and synthetic fixtures. Indexes must not become an independent editable knowledge store.

## Retrieval contract

The primary request is task-oriented: prepare context for a workspace, project, and task under a token budget. Return compact Markdown for agents and structured data for tools.

Default context contains relevant current accepted decisions, constraints, facts, open questions, and conflicts, with stable identifiers and claim-level citations. Include verification and evidence-availability signals. Proposals are labeled separately. Include links or retrieval descriptors to inspect evidence and history.

Support progressive retrieval: workspace index, project summary, relevant records, then supporting passages. Prefer bounded context to loading entire sessions or the whole wiki. An agent can request a specific record, its decision history, or its source evidence.

Historical retrieval must distinguish what was effective at a past time from what the brain knew at that time. Never infer an effective date from ingestion time. Missing dates or incomplete history produce qualified results rather than fabricated precision.

## Agent skill and commands

Agents are explicit producers and consumers alongside automatic capture. A portable Lore skill teaches when to retrieve context, preserve durable outcomes, and cite evidence. Thin agent adapters expose commands using the native invocation format of each runtime; not all runtimes support namespaced slash commands.

| Canonical command | Purpose                                                                             | Shared CLI operation |
| ----------------- | ----------------------------------------------------------------------------------- | -------------------- |
| `/lore:context`   | Prepare task-relevant project context                                               | `lore context`       |
| `/lore:remember`  | Record an excerpt, decision, fact, question, or correction from the current session | `lore record`        |
| `/lore:capture`   | Submit an external link, file, or supplied content                                  | `lore capture`       |
| `/lore:history`   | Retrieve a record's decision and supersession history                               | `lore history`       |

The skill retrieves context before substantial project work and contributes durable outcomes at meaningful checkpoints. Contributions identify their project, source session or source reference, supporting evidence, and knowledge kind. Proposals remain proposals until adoption is evidenced.

Commands accept structured input and return structured data or compact Markdown. Agents use the shared interface rather than bypassing reconciliation with independent file writes. Hooks remain lightweight capture triggers; they do not replace the skill or explicit commands.

Recording a contribution works without a running daemon: the CLI durably queues it locally and returns a contribution identifier and pending status. Enrichment and publication happen when the daemon runs. Context and history can read the last published state while reporting processing backlog; queue acceptance must not be reported as completed knowledge publication.

## Initial implementation boundary

Build a narrow end-to-end slice first:

1. Generic capture envelope and source/evidence identity model.
2. Manual original-note and external-link capture.
3. Harness session evidence adapter.
4. One external reader selected after verifying authenticated local access and change-detection paths.
5. Evidence-backed decision extraction, reconciliation, and supersession.
6. Private OKF bundle plus task-context retrieval.
7. Portable Lore skill and native adapters for the four canonical agent commands.

Other providers extend the same contract. A graph UI, broad organization-wide monitoring, hosted service, provider-installed bots, and a research-agent platform are outside the initial slice.

## Validation

Use synthetic fixtures to verify duplicate delivery, edited notes, multi-source repetition, missing access, proposals versus agreements, scoped supersession, conflicting evidence, citation resolution, interrupted processing, and concurrent updates. Verify retrieval returns current decisions by default and preserves access to historical evidence. Validate the bundle against a pinned OKF version and validate the additional decision conventions separately.

Success means a fresh coding-agent session can answer: What applies to this task, why, who decided, what changed, and where can I inspect the evidence?

## Open implementation questions

- Where Gemini notes arrive and which initial external source is accessible.
- Provider API, authentication, revision, export, and polling capabilities accessible from the machine.
- Local service lifecycle, model execution, refresh cadence, and transient cache expiry. Local storage and orchestration do not imply that inference runs on-device; model execution needs a separate choice.

These do not change the capture and knowledge boundaries above; resolve them before planning the affected integration work.

## Design references

- [OKF v0.3 specification](https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md): portable representation, provenance, verification, lifecycle, extensions, and progressive disclosure. Pin the implementation to a reviewed revision.
- [Google introduction](https://cloud.google.com/blog/products/data-analytics/how-the-open-knowledge-format-can-improve-data-sharing): original motivation; describes the earlier v0.1 format.
- [LLM Wiki](https://llm-wiki.net/) and [repository](https://github.com/nvk/llm-wiki): compilation, provenance checks, maintenance, bounded querying, and separation of operational session memory from curated knowledge.
- Existing Harness session artifact extraction and handoff designs: local capture and event-level provenance.
