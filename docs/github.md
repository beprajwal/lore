# GitHub sources

Lore reads GitHub through an existing authenticated [`gh` CLI](https://cli.github.com/manual/gh_api). Install and authenticate it separately with read access to the repositories you select. Lore invokes only `gh api --method GET --hostname github.com`; it does not read tokens, configure authentication, post comments, approve reviews, or change repository content.

The executable defaults to `gh` on `PATH`. Set `LORE_GH_BIN` or the reader's `binary` option when a worker needs an absolute path.

## Read a source

```sh
printf '%s\n' '{"kind":"url","resource":"https://github.com/example/project/pull/7","retention":"reference"}' |
  lore read-github --options '{"binary":"/opt/homebrew/bin/gh"}'
```

PR sources include the body and all bounded pages of issue comments, review submissions, and inline review comments. Each entry preserves its ID, author login, timestamps, and an exact comment/review URL. Inline comments also include available file, line, reply, commit, and diff context. The source records `state`, `merged_at`, draft status, and head SHA separately: a closed PR is not automatically a merged PR, and an old proposal in its body can be corrected by later discussion.

A PR URL with a comment anchor or `/files` is read as the whole canonical PR conversation. The retained evidence locator can still point to the exact `#issuecomment-…`, `#pullrequestreview-…`, or `#discussion_r…` entry. Source output clearly identifies omitted commit diffs, linked documents, attachments, deleted comments, and separately resolved review-thread status. A submitted approval is an attributable review event; extraction must still establish the scope of any accepted decision from evidence.

The reader also accepts commit-pinned file URLs:

```text
https://github.com/example/project/blob/0123456789abcdef0123456789abcdef01234567/adr/decision.md
```

The commit must be a full 40-character hexadecimal SHA. Branch or tag URLs such as `/blob/main/…` are rejected for pinned-file capture. Lore reads the file through the repository contents API, decodes base64 or requests raw text when required, and preserves the commit and blob SHA. Directories, malformed encodings, non-UTF-8 files, NUL-containing binaries, and oversized files fail visibly.

The output is `{ "content": "…", "title": "…", "revision": "…" }`. A PR revision includes its head SHA and a hash of the complete fetched conversation, so conversation edits can change the source revision even if no code commit changes. Lore separately maintains its content-based revision identity.

## Discover configured repositories

A connector searches metadata for PRs within explicitly configured repositories:

```json
{
  "connectors": [
    {
      "id": "github-platform",
      "provider": "github",
      "workspace": "example",
      "project": "platform",
      "options": {
        "repositories": ["example/project", "example/docs"],
        "query": "schema",
        "after": "2026-06-01",
        "pageSize": 100,
        "maxPages": 2
      },
      "readerOptions": { "binary": "/opt/homebrew/bin/gh" },
      "maxCaptures": 5,
      "baseline": true
    }
  ]
}
```

`lore sync --baseline --connector github-platform` records a metadata baseline without capturing existing conversations. Later `lore sync --connector github-platform` scans for new or changed metadata and queues bounded captures. Full conversations are fetched by the reader when those captures process. The generic connector layer manages durable pending work and enqueue receipts.

Each repository is searched with `is:pr repo:OWNER/NAME`, the optional query, and an optional `updated:>=AFTER` restriction. Empty `query` searches all PRs in the selected repositories; there is no implicit account-wide or organization-wide scope. `after` accepts a date or RFC3339 timestamp. Search results must actually contain PR metadata and match the selected repository. Discovery returns body-free source references and update timestamps; it does not fetch PR bodies or review content.

[GitHub search](https://docs.github.com/en/rest/search/search) exposes at most 1,000 results per search. Lore rejects a larger result count, `incomplete_results`, changing totals during pagination, repeated results, invalid metadata, and page-cap exhaustion. No partial discoveries are returned on those failures. Narrow the query or split its date range before retrying. Defaults are 100 results per page and two pages per repository; configured bounds are 1–100 results and 1–10 pages. Search indexing and update timestamps have provider limitations, so a completed bounded query is not a completeness claim for all repository history.

## Limits and evidence

Each CLI call defaults to a 45-second timeout, a 16 MiB response limit, and sanitized errors that omit provider stderr. Full source output is capped at 2 MiB. PR conversation collections are limited to ten pages of 100 entries each; reaching another page fails the whole source rather than publishing a partial conversation. Provider pagination links are validated, and only the next page number is used for another fixed GitHub API request.

External source retention is `reference`: knowledge keeps source identities and supporting excerpts. Full captured input can remain transiently in the durable retry queue until publication succeeds. Reading a PR does not establish acceptance of every proposal, and merging code does not prove deployment.

The Go APIs are `ReadGitHub(ctx, SourceInput, GitHubOptions)` and `DiscoverGitHub(ctx, GitHubDiscoveryConfig, GitHubOptions)`. Options select a binary and a `time.Duration` timeout. Discovery returns `[]DiscoveredSource`; the generic connector layer supplies the native reader command.

API details follow GitHub's primary documentation for [PRs and their issue/review comment links](https://docs.github.com/en/rest/pulls/pulls), [search limits](https://docs.github.com/en/rest/search/search), and [repository file contents and raw fallback](https://docs.github.com/en/rest/repos/contents).
