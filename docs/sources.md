# Inspect and retrieve sources

`lore source` resolves a record ID, retained source ID, or exact source resource in one workspace:

```sh
lore source --workspace work <record-id>
lore source --workspace work <source-id> --json
lore source --workspace work 'https://docs.google.com/document/d/DOCUMENT_ID/edit' --fetch
```

The default response shows retained source references, revision identifiers, availability observations, and bounded exact excerpts. It includes source-only captures that produced no knowledge records. It does not fetch external bodies or expose retained original bodies. A source ID or resource can have multiple retained revisions; they are listed separately. A record can have a main source plus additional supporting sources. `--fetch` retrieves only the first listed source and discloses that choice.

For a brain-owned original, retrieval reads the retained original document and restores its body byte for byte, preserving the author's trailing newlines. Hosted Google, GitHub, Slack, and Granola resources use Lore's native provider adapters with matching configured connector access. Other sources reuse the queued reader when available or explicitly resolve the retained URL/file. Native agent sources reuse the record's queued reader arguments, including its original byte bounds and guards, so later appended conversation turns are excluded.

## Capture supported provider links directly

```sh
lore capture 'https://docs.google.com/document/d/DOCUMENT_ID/edit' --workspace work
lore capture 'https://github.com/OWNER/REPOSITORY/pull/123' --workspace work
```

Supported Google Docs/Drive/Gmail identities, GitHub pull requests and pinned blobs, Slack threads, and Granola meetings automatically use the native provider reader. Existing configured CLIs or explicitly named token environments supply access. No reader JSON is needed for ordinary supported links. Explicit source content or reader arguments take precedence. Unsupported paths on recognized provider hosts and authorization failures stop with an error instead of capturing website HTML. If multiple access configurations match the same source, choose an explicit reader to select the account. Other HTTP sources keep ordinary bounded HTTP retrieval.

Fetching never publishes a record, changes retention, or saves another source copy. The response reports both retained and fetched content revisions and whether they match. External retrieval reads the source available now; a changed revision is not a reconstruction of its earlier content. Deleted, rewritten, inaccessible, or unsupported source files may be unavailable even when their retained evidence remains readable.

Use `--json` for structured metadata and an optional `content` field. Full content appears only when `--fetch` is explicitly supplied. Provider credentials stay in the configured CLI or named environment variable; embedded-credential URLs are rejected.
