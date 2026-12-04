# Retrieval, review signals, and corrections

Task context ranks complete words using their rarity across the workspace records. Titles, scopes, claim bodies and project names provide weighted relevance signals. Exact record IDs are supported. Common question words do not cause unrelated records to match. Current accepted decisions win equal-relevance ties; proposals remain explicitly labeled. This is deterministic lexical retrieval, not semantic similarity search. Use the workspace/project wiki when an unfamiliar term produces no matches.

Reconciliation uses the same ranking across all project records before selecting its bounded candidate set. Prior records supported by the changed source are considered first even when the new document removed their original wording. This allows review without assuming removal means withdrawal, replacement, or organizational acceptance.

## Evidence freshness

Source references expose `freshness`, `latestRevision`, and `latestObservedAt`:

- `current`: the retained evidence revision matches the latest unambiguous observed revision in Lore.
- `changed`: another revision was observed later. Context labels the evidence **NEEDS REVIEW** while preserving the record's body, decision state, old revision, and citations.
- `unknown`: retained metadata cannot establish an unambiguous revision order or the source document is unavailable in the bundle.

These are derived from retained revision metadata; they are not live access checks. Availability is separate and reflects the last attempted check. A changed source does not establish that an old decision was revoked. Multiple copies do not establish independent corroboration. When two different revisions have the same observation time, Lore reports uncertainty rather than choosing a hash as a chronology.

## Explicit editorial corrections

A correction fixes an extraction or transcription error; it does not claim the world changed. Submit it through the normal manual `record --stdin` contract with:

```json
{
  "workspace": "work",
  "project": "api",
  "author": "Mira",
  "source": {
    "kind": "note",
    "resource": "correction:meeting-date",
    "content": "The meeting is Thursday, not Friday.",
    "retention": "original"
  },
  "records": [{
    "kind": "fact",
    "title": "Meeting date corrected",
    "body": "The meeting is Thursday.",
    "corrects": ["existing-record-id"],
    "correctionReason": "The original extraction transcribed the weekday incorrectly.",
    "evidence": [{"quote": "The meeting is Thursday, not Friday."}]
  }]
}
```

The correction targets exactly one existing record with matching kind, project and scope. A nonempty author and reason are required. `corrects`, `supports`, `supersedes`, and `revokes` cannot be mixed. Automatic extractors cannot emit editorial corrections. Decision corrections must independently pass the ordinary acceptance rules; a correction cannot accept a proposal by itself.

Lore publishes a new immutable record, keeps the old record and its evidence, and adds an explicit `correctedBy` link. Current context hides the corrected record, while `history` traverses both directions. Correct the latest correction to extend a chain. Real-world replacements and withdrawals continue to use `supersedes` and `revokes`; a correction never generates OKF `superseded_by`.

Contribution author attribution is retained in source references. It identifies the supplied contribution attribution, not an inferred provider author or independent verification.

`--as-of` still uses explicit effective dates and does not reconstruct what Lore knew at an earlier observation time. Editorial corrections apply to the interpreted history, rather than replaying an earlier incorrect extraction. Arbitrary direct edits to authoritative Markdown do not have automatic revision history; use the explicit correction interface when a provenance-preserving correction is needed.
