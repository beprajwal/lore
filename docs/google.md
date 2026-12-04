# Google Workspace sources

Lore uses an existing authenticated [`gws` CLI](https://github.com/googleworkspace/cli) for read-only Google Drive, Docs, and Gmail access. Install and authenticate `gws` separately with the accounts and read permissions you intend Lore to use. Lore does not configure credentials, request new scopes, or modify provider content.

`gws` must be on the worker's `PATH`. Set `LORE_GWS_BIN` or the reader's `binary` option to select an absolute executable when a background worker has a different environment. Existing Google permissions determine which sources can be discovered and read.

## Read one source

The native reader accepts a `SourceInput` JSON object on stdin:

```sh
printf '%s\n' '{"kind":"url","resource":"https://docs.google.com/document/d/DOCUMENT_ID/edit","retention":"reference"}' |
  lore read-google --options '{"binary":"/opt/homebrew/bin/gws"}'
```

It returns `{ "content": "…", "title": "…", "revision": "…" }`. The provider revision is separate from Lore's content hash. Reader output contains coverage notes that make omitted content visible to extraction.

Supported source identities and coverage:

| Source | Stable resource | Read coverage |
| --- | --- | --- |
| Google Docs | `https://docs.google.com/document/d/ID/edit` | All nested tabs, body paragraphs, tables, headers, footers, footnotes, and table-of-contents text. Suggestions are omitted; file comments and replies are available with `includeComments`. |
| Drive file | `https://drive.google.com/file/d/ID/view` or `https://drive.google.com/open?id=ID` | DOCX, UTF-8 plain text, Markdown, and CSV. Native Docs are routed to the Docs reader. |
| Gmail message | `https://mail.google.com/mail/u/0/?lore_message=HEX_ID` | Full MIME body and Date, From, To, Cc, Subject, message ID, and Gmail internal date. |
| Gmail thread | `https://mail.google.com/mail/u/0/?lore_thread=HEX_ID` | Full readable bodies and attribution headers for every returned message. |

Gmail browser fragments such as `#all/…` are rejected because fragments do not survive Lore's source-identity normalization. Use the explicit query IDs above. A message's delivery time, its Date header, and any meeting date mentioned in its content are different forms of evidence.

For multipart alternative mail, the reader prefers plain text and uses HTML text as a fallback. It decodes encoded headers and declared text charsets. Attachments are excluded; a body stored only behind an attachment ID fails visibly rather than substituting a snippet. Images, drawings, OCR, PDF conversion, and arbitrary binary files are unsupported. Embedded DOCX comments and tracked changes are omitted; Drive file comments can be requested separately. Generated meeting notes remain generated reports, even when their own headings say “Decisions” or “Aligned”; those labels do not independently verify a speaker's words or acceptance.

## Include document conversations

Set `includeComments: true` in `readerOptions` or pass it to `lore read-google --options` to include Drive comments on Google Docs and supported Drive files. The default is false. Requested comments and embedded replies include provider IDs, author display names and email addresses when supplied, creation/modification times, resolution state, reply actions, quoted file context, and comment/reply locators. These author fields are provider attribution, not independently authenticated identities.

The reader lists up to 20 pages of 100 comments. Invalid metadata, excessive replies, repeated continuation tokens, read failures, or another page beyond the cap fail the entire source. It never returns a document body with a silently incomplete requested conversation. Deleted entries retain metadata and a deletion marker; old deleted text is omitted. Full document-plus-conversation text still must fit the 2 MiB source limit.

Comment text participates in the content hash even when the document's provider revision does not change. Drive discovery metadata does not guarantee detection of comment-only updates. Configure an explicit source watch using the comment-enabled reader when those updates must be re-read independently of file metadata discovery. Gmail attachments remain unsupported and visibly omitted.

## Discover configured sources

Add explicit scopes to `config.json` under the Lore home:

```json
{
  "connectors": [
    {
      "id": "google-project-notes",
      "provider": "google",
      "workspace": "example",
      "project": "platform",
      "options": {
        "driveQueries": ["trashed = false and name contains 'Architecture'"],
        "mailQueries": ["-in:spam -in:trash subject:\"Architecture Review\""],
        "after": "2026-06-01T00:00:00Z",
        "pageSize": 100,
        "maxPages": 2
      },
      "readerOptions": { "binary": "/opt/homebrew/bin/gws", "includeComments": true },
      "maxCaptures": 5,
      "baseline": true
    }
  ]
}
```

Queries use the provider's own syntax: [Drive file queries](https://developers.google.com/workspace/drive/api/guides/search-files) and [Gmail searches](https://developers.google.com/workspace/gmail/api/guides/filtering). There are no built-in organization names, project keywords, or broad account-wide searches. Configure an appropriate MIME filter if you want discovery to return only formats the reader can convert.

Run `lore sync --baseline --connector google-project-notes` to record the current metadata without enqueueing existing bodies. Subsequent `lore sync --connector google-project-notes` scans discover changed/new metadata and enqueue captures within the connector's limit. Native readers fetch full bodies when the queue processes those captures. Use the runtime's status and job views to inspect unavailable sources and failures.

Discovery itself lists metadata only. Drive discoveries use stable file IDs and provider versions, falling back to modification timestamps; Gmail discoveries use immutable message IDs. Overlapping queries deduplicate by source ID. Optional `after` accepts RFC3339 or `YYYY-MM-DD`: it adds a strict Drive modification-time lower bound and a Gmail `after:` delivery-time filter. It is an explicit query restriction, not a promise of complete historical coverage.

Every query must finish within its configured page bound. Provider errors, incomplete Drive searches, invalid metadata, repeated tokens, and page-cap exhaustion return an error with no partial discovery result. Narrow a capped query or intentionally increase `maxPages` before retrying. Defaults are 100 results per page and 2 pages per query; bounds are 1–500 results and 1–100 pages.

## Limits and retention

Each `gws` call defaults to 45 seconds. JSON responses are bounded to 16 MiB, downloads to 8 MiB, and readable source output to 2 MiB. Downloads live in private temporary directories and are removed after conversion or failure. DOCX decompression and readable output are also bounded. Unsupported or malformed content fails visibly.

External sources use `reference` retention: Lore retains attributable excerpts and source references in knowledge, while the durable capture queue may hold the transient full input until publication succeeds. Failed jobs remain retriable. Omitted attachments or comments cannot support extracted claims. Provider stderr is not included in error messages because it may contain sensitive account or authentication details.

The Go APIs are `GoogleReader(ctx, SourceInput, GoogleOptions)` and `DiscoverGoogle(ctx, GoogleDiscoveryConfig, GoogleOptions)`. `GoogleOptions` selects a binary, a `time.Duration` timeout, and opt-in `IncludeComments`. Discovery returns `[]DiscoveredSource` containing a stable key, revision, and body-free `SourceInput`; the generic connector layer supplies the reader argv and handles baseline/cursor persistence and enqueue receipts.
