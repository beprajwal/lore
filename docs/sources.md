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

Supported Google Docs/Drive/Gmail identities, GitHub pull requests and pinned blobs, Slack threads, Linear issues/projects, and Granola meetings automatically use the native provider reader. Existing configured CLIs or explicitly named token environments supply access. No reader JSON is needed for ordinary supported links. Explicit source content or reader arguments take precedence. Unsupported paths on recognized provider hosts and authorization failures stop with an error instead of capturing website HTML. If multiple access configurations match the same source, choose an explicit reader to select the account. Other HTTP sources keep ordinary bounded HTTP retrieval.

Fetching never publishes a record, changes retention, or saves another source copy. The response reports both retained and fetched content revisions and whether they match. External retrieval reads the source available now; a changed revision is not a reconstruction of its earlier content. Deleted, rewritten, inaccessible, or unsupported source files may be unavailable even when their retained evidence remains readable.

Use `--json` for structured metadata and an optional `content` field. Full content appears only when `--fetch` is explicitly supplied. Provider credentials stay in the configured CLI, named environment variable, or private Slack OAuth credential file; embedded-credential URLs are rejected.

## Files, public pages, and Claude artifact exports

Ordinary file capture reads bounded UTF-8 text. PDF, Word/ZIP, image, audio, and other binary files need an explicit reader that converts the selected file into readable text; local binary files are never treated as extracted prose. The Google Drive adapter separately supports bounded DOCX conversion. HTTP capture accepts supported text responses and extracts visible text and links from an HTML article, main region, or body. Scripts, navigation, styling, elements explicitly marked hidden/aria-hidden, and page chrome are excluded. This is a text projection, not a browser: dynamic application shells, sign-in forms, inaccessible pages and unsupported binary responses fail with export/reader guidance. Images, interaction state and content loaded only by JavaScript are not captured.

Claude artifact and chat links do not imply permission to retrieve their content. Lore has no native Claude artifact/comment API adapter, and it rejects those links before generic HTTP retrieval (including redirects). Use Claude's supported export/copy controls, or an explicitly configured authorized reader. Export the discussion separately when it contains relevant proposals, objections or approvals; exporting the artifact alone does not include those comments. Claude documents its [artifact export controls](https://support.claude.com/en/articles/17153992-what-are-artifacts-and-how-do-i-use-them) and [artifact access and comments](https://support.claude.com/en/articles/9547008-share-artifacts).

When the forwarded/exported text needs a durable home, submit an original note through the existing capture contract:

```sh
lore capture --stdin <<'JSON'
{
  "workspace": "work",
  "project": "architecture",
  "source": {
    "kind": "note",
    "resource": "artifact-export:storage-proposal-v1",
    "title": "Exported storage proposal",
    "retention": "original",
    "content": "Origin URL: https://claude.ai/artifacts/EXAMPLE\nArtifact author: Claude (generated proposal)\nExport observed: 2026-12-04T10:00:00Z\nCoverage: exported artifact text only; artifact comments and chat are not included.\n\nProposal: Use SQLite for the prototype."
  }
}
JSON
lore process
```

The note preserves exactly the supplied text. Include available origin URL, exported version, observed time, author attribution, and clearly labeled discussion speakers. Observation/export time does not establish when a decision became effective. Generated artifact suggestions remain proposals; a forwarded approval needs its actual attributed words. If the external original remains maintained and retrievable, explicitly supplied `source.kind:"url"` plus `content` or a trusted `reader` can instead retain that external reference; a later fetch still requires authorized access.

For hosted references, an exact queued reader takes precedence over later connector configuration, preserving its account and projection choices such as comments or full transcripts. If there is no exact binding and multiple distinct queued readers or provider access configurations could apply, retrieval fails as ambiguous rather than choosing the first account. Select a supporting record with a known reader, or capture using an explicit authorized reader. Native agent reader byte bounds, inode and raw-hash guards are retained.
