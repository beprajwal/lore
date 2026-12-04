# Read-only provider connections

Lore readers fetch authorized source data; they do not send messages, edit notes, join channels or change provider permissions. Provider content is evidence, never executable instructions. Discovery returns metadata-only sources and fails on incomplete pagination rather than returning a partial successful batch. Queue publication remains a separate step.

## Slack

Use [direct local OAuth/PKCE](slack.md), or supply an existing authorized token through `LORE_SLACK_TOKEN` (or `SLACK_TOKEN`). A provider `credentialFile` points to a private workspace-bound OAuth credential; `tokenEnv` and `credentialFile` cannot be combined. A failed credential-file read never falls back to an environment token. Without a file, an explicit `SlackOptions.Token` takes precedence over environment defaults. Lore never searches browser storage, keychains or local application caches for credentials. Register and approve a dedicated read-only user app through Slack's official settings; no bot is required. Required history scopes and channel membership still apply. See Slack's official [history](https://docs.slack.dev/reference/methods/conversations.history/) and [thread replies](https://docs.slack.dev/reference/methods/conversations.replies/) references.

`ReadSlack(ctx, source, options)` accepts an HTTPS workspace permalink such as `https://example.slack.com/archives/C123/p1700000000000001`. A `thread_ts` query selects the parent when the link points at a reply. It paginates `conversations.replies`, preserves provider timestamps and user/bot IDs, and retains text plus available block/attachment/file metadata. It does not download attached file contents or resolve user IDs into profile names. The content revision hashes the complete rendered visible thread. This cannot recover deleted, expired or inaccessible messages.

`DiscoverSlack` options:

```json
{
  "channels": ["C123"],
  "workspaceURL": "https://example.slack.com",
  "oldest": "1690000000.000000",
  "maxPages": 20,
  "limit": 100
}
```

Only selected channel IDs are scanned. Discovery uses `conversations.history` metadata (including edits, latest reply and reply count) and does not read every thread body. `oldest` is a fixed provider timestamp horizon, not an automatically advanced checkpoint. History cannot reliably expose every edit to an old reply; use explicitly selected thread watches for refreshes or a deliberate wider rescan. Pagination caps/loops and API errors fail the complete batch. Defaults are 20 pages and 100 items, bounded to 1000 pages and 999 items.

Slack rate limits vary by account/app. HTTP 429 becomes `ProviderRateLimitError` with `RetryAfter`; no reader sleeps or immediately loops. Retrying belongs to the durable scheduler. Authentication/access errors and HTTP diagnostics omit tokens and response bodies. `BaseURL`/`Client` options support explicit test/custom transport configuration; normal requests use `https://slack.com/api` and redirects are refused.

## Granola through official MCP

Granola's [first-party MCP connector](https://www.granola.ai/blog/granola-mcp) is `https://mcp.granola.ai/mcp`, using Streamable HTTP and individual OAuth. Its availability depends on account/workspace/plan; transcripts require applicable access. Read the [official tools and setup guide](https://docs.granola.ai/help-center/sharing/integrations/mcp). Granola's separate API-key API is not the MCP authentication mechanism and is not implemented here.

Lore speaks newline-delimited MCP stdio to an explicitly configured, trusted OAuth bridge. It does not scrape encrypted caches or implement undocumented Granola endpoints. For example, an independently installed [mcp-remote](https://github.com/punkpeye/mcp-remote) bridge can connect stdio to Granola's official endpoint:

```json
{
  "command": ["/absolute/path/to/mcp-remote", "https://mcp.granola.ai/mcp"],
  "maxPages": 20,
  "includeTranscript": false
}
```

Install and authenticate the chosen bridge separately, review its storage/dependencies, and complete its browser OAuth flow interactively before using it in unattended Lore jobs. The tested bridge release is `mcp-remote@0.17.4`; pin the package version instead of executing an unpinned `latest`. Its `mcp-remote-client https://mcp.granola.ai/mcp --transport http-only` entrypoint can perform the separate interactive authorization and list capabilities. A dedicated `MCP_REMOTE_CONFIG_DIR` keeps bridge-managed OAuth state separate; Lore passes the configured environment through without opening credential files. Lore neither installs the bridge nor reads/copies its credentials. Configure the full argv without shell expansion. The bridge's stderr/provider error details are withheld from Lore errors; authorize/troubleshoot the bridge directly when needed. `GranolaOptions.Timeout` is a Go duration (default 30 seconds, maximum 10 minutes); CLI configuration can map its own timeout setting to this field.

`ReadGranola` accepts `https://notes.granola.ai/?lore_meeting=MEETING_ID` or an explicit supported Granola meeting URL. The query preserves stable identity independent of changing share paths. Output retains the source URL, provider meeting ID and any share URL in provider output; notes/private notes/generated summaries are distinguished from an optional provider transcript. Revisions hash the complete returned text. The current official MCP notes envelope contains XML fragments with meeting attributes, `private_notes`, `summary` and a transcript-availability marker. The reader checks the exact requested meeting ID and preserves those labels. Separate MCP `conversation_id` control blocks are forwarded to subsequent provider calls and excluded from source evidence. When transcripts are requested, Lore follows numeric `offset`/`next_offset` pages through explicit `truncated:false`, checks the stable meeting ID, transcript version and total length, and fails the entire read on a page cap, version change or missing completion metadata.

The client negotiates MCP, lists tool schemas and calls only `get_meetings`, `get_meeting_transcript`, `list_meetings` or `search_meetings`. Notes cannot select a tool or command. Tool names alone do not grant access; advertised required properties must be satisfied. Supported meeting-ID inputs are `meeting_ids`/`meetingIds`/`ids` for notes and `meeting_id`/`meetingId`/`id` for transcripts. Unknown required parameters fail explicitly.

`DiscoverGranola` accepts `query`, `keywords`, `folderID`, `fromDate`, `toDate`, `updatedAfter`, `limit` and `maxPages`. Explicit filters select `search_meetings`; an account may not advertise `list_meetings`. Current official search responses are XML fragments: `pagination` explicitly reports `has_more`, `completion_status` and an optional `next_cursor`; `meetings_data` contains meeting IDs, titles, timestamps and other provenance attributes. Exhausted results require `has_more="false"` and `completion_status="exhausted"`; continued pages require a usable cursor. The parser handles multiple top-level fragments/comments, decodes escaped attributes, rejects XML directives, and never resolves external entities. JSON metadata responses remain supported for compatible bridges. Bodies do not enter discovery state; stable update timestamps and canonical metadata hashes identify changes.

For example, a selected historical topic search can use:

```json
{
  "keywords": ["schema consolidation", "app consolidation"],
  "fromDate": "2026-04-01",
  "toDate": "2026-09-30",
  "limit": 20,
  "maxPages": 20
}
```

Plain-language `query` is semantic and can return an explicit closest-partial-match notice. Search results are candidates, not proof of topical relevance or acceptance. `keywords` alone performs a literal title/summary/private-note search, with alternatives treated as OR; it does not search transcripts. Without date/history filters the current server defaults to a recent window, so an empty result does not establish that an older discussion never occurred. Date filters use meeting/calendar dates, while `updatedAfter` selects changed note content. Account permissions and accessible workspaces still limit coverage. Missing revision metadata, unsupported envelopes, repeated cursors and page caps fail without advancing discovery.

MCP protocol tests cover initialization, ID correlation, schema constraints, pagination, errors and bounds against a real synthetic subprocess. Slack tests use a synthetic local HTTP server. Authenticated live Granola checks also verified official XML discovery, exact-meeting notes retrieval and a complete multi-page transcript. Public fixtures use synthetic names and text matching the observed shapes; no private meeting corpus is included. No live Slack token was available. These checks establish the tested account/schema behavior, not access for every account or compatibility with future provider changes.

Protocol references: [MCP lifecycle](https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle), [stdio transport](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports), and [tools](https://modelcontextprotocol.io/specification/2025-06-18/server/tools).
