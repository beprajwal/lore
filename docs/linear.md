# Linear through the existing CLI

Lore uses your authenticated `linear` CLI for fixed read-only GraphQL queries. It never reads or stores the CLI credential, issues mutations, or creates issues, comments, webhooks, or permissions. Authentication remains with the CLI.

```sh
linear auth list
linear auth whoami --workspace your-workspace
```

Configure the workspace slug and expected organization/user IDs. Each operation verifies provider identity and rejects links from another workspace. `doctor` checks CLI availability without querying the account.

## Coverage

Supported `https://linear.app/<workspace>/issue/...` and `/project/...` sources retain URLs, stable IDs, author/time attribution, descriptions, authored comments and supported history. Projects include supported updates and their discussion. Linked attachments remain references; file contents are not downloaded. Current state and transitions are observations, not proof of architectural acceptance. Missing, deleted or inaccessible history cannot be reconstructed.

Issue history includes state/title changes and description-edit markers, not previous full descriptions. Project history preserves raw entries; the schema does not separately expose an actor for those entries. Comments include available reply-parent IDs and inline quoted text. Reactions, attachment bodies and external linked documents are outside this projection. Member issues are discovered as separate sources. Source identity excludes mutable issue titles and project name prefixes, so renames retain one history while the projection preserves the provider's returned URL.

Supported child collections are fully paginated or fail visibly. Partial GraphQL errors, repeated/missing cursors, page caps, wrong-entity responses, identity mismatch and oversized sources never produce a successful partial capture. Native failures do not fall back to Linear's website or login HTML.

```sh
lore read-linear --options '{"binary":"/absolute/path/to/linear","workspace":"your-workspace","organizationID":"11111111-1111-4111-8111-111111111111","userID":"22222222-2222-4222-8222-222222222222"}' <<'JSON'
{"kind":"url","resource":"https://linear.app/your-workspace/issue/ENG-123/example"}
JSON
```

## Selected-project discovery

Add a connector to `~/lore/config.json` using actual selected project IDs:

```json
{
  "id": "linear-project",
  "provider": "linear",
  "workspace": "work",
  "project": "project-name",
  "intervalMs": 3600000,
  "maxCaptures": 5,
  "baseline": true,
  "readerOptions": {
    "binary": "/absolute/path/to/linear",
    "workspace": "your-workspace",
    "organizationID": "11111111-1111-4111-8111-111111111111",
    "userID": "22222222-2222-4222-8222-222222222222",
    "maxPages": 20,
    "pageSize": 50
  },
  "options": {
    "projects": ["33333333-3333-4333-8333-333333333333"],
    "includeArchived": true,
    "maxPages": 20,
    "pageSize": 50
  }
}
```

Before the first scan, pin `reader` to `["/stable/path/to/lore","read-linear","--options","<compact JSON matching readerOptions>"]`. Interactive commands and the daemon must use the same stable reader path. A versioned Homebrew installation directory is unsuitable. Reader options and command arguments contain no credentials.

Use `lore sync --connector linear-project --baseline` for a metadata-only baseline. A deliberate historical backfill uses a new connector with `baseline:false`; discovery durably queues revisions under the capture limit. Child metadata participates in revision detection rather than relying only on a parent issue's timestamp. Full bodies are fetched during processing, with references and supporting evidence retained in the knowledge store.

References: [GraphQL](https://linear.app/developers/graphql), [pagination](https://linear.app/developers/pagination), [filtering](https://linear.app/developers/filtering). The installed CLI's `linear schema` provides the current field reference.
