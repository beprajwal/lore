---
type: Decision
title: Events
generated: 
  by: lore/0.1.0
  at: 2026-12-03T15:20:05.243Z
status: stable
sources: 
  - id: e-686b32a27141a5113bb4d768
    resource: /originals/s-6f269b176637a85ed652984b-c5e176475ef4c8d7beb36e4d.md
    title: meeting:legacy-two
  - id: e-ff3061d9d51c3bf71bd12232
    resource: /originals/s-ab9bbf31134df67dda39391b-0fa810f505b942da326d0327.md
    title: email:legacy-followup
x-lore-record: 
  id: legacy-events
  kind: decision
  title: Events
  decisionState: accepted
  decisionMaker: Ada
  acceptanceEvidence: Ada accepted events. Replace polling for ingestion.
  scope: ingestion
  effectiveAt: 2026-11-01T00:00:00Z
  supersedes: 
    - legacy-polling
  evidence: 
    - quote: Ada accepted events. Replace polling for ingestion.
  path: decisions/legacy-events.md
  workspace: krane
  project: ingestion
  source: 
    id: s-6f269b176637a85ed652984b
    kind: note
    resource: meeting:legacy-two
    title: meeting:legacy-two
    revision: b6e5e682ad6c3163df0332bf91f7c001a56e018bb5114cf330b95ef5d62b9807
    observedAt: 2026-12-03T15:20:05.241Z
    retention: original
    path: originals/s-6f269b176637a85ed652984b-c5e176475ef4c8d7beb36e4d.md
    availability: available
  generatedAt: 2026-12-03T15:20:05.243Z
  verification: unverified
  additionalSources: 
    - source: 
        id: s-ab9bbf31134df67dda39391b
        kind: note
        resource: email:legacy-followup
        title: email:legacy-followup
        revision: f0e350958c0aec395e0c30d655745a36419fcd872f5b06be34aec029124c81ae
        observedAt: 2026-12-03T15:20:05.256Z
        retention: original
        path: originals/s-ab9bbf31134df67dda39391b-0fa810f505b942da326d0327.md
        availability: available
      evidence: 
        - quote: The ingestion service uses events.
---
# Events

## Summary

Use events for ingestion.

## Evidence

Supported by [^e-686b32a27141a5113bb4d768], [^e-ff3061d9d51c3bf71bd12232].

> Ada accepted events. Replace polling for ingestion.

[^e-686b32a27141a5113bb4d768]: [meeting:legacy-two](/originals/s-6f269b176637a85ed652984b-c5e176475ef4c8d7beb36e4d.md), revision b6e5e682ad6c3163df0332bf91f7c001a56e018bb5114cf330b95ef5d62b9807

> The ingestion service uses events.

[^e-ff3061d9d51c3bf71bd12232]: [email:legacy-followup](/originals/s-ab9bbf31134df67dda39391b-0fa810f505b942da326d0327.md), revision f0e350958c0aec395e0c30d655745a36419fcd872f5b06be34aec029124c81ae
