# Read-only Linear provider

The user approved reusing the authenticated Linear CLI to capture selected consolidation issues, authored comments, project updates, and issue status changes. This follows Lore's existing provider/queue/evidence architecture; no new credential flow or hosted service is needed.

## Design

Use only fixed GraphQL queries through an explicitly configured `linear api --workspace <slug>` process. Keep CLI-owned credentials out of Lore. Bind reads to a workspace slug, organization ID, and user ID; reject mismatched links or identities. Preserve provider URLs, stable IDs, author/date attribution, exact text, current state, and explicit issue history. State transitions remain implementation events, not implicit architectural acceptance.

Readers support Linear issue and project URLs. Issue sources include description, comments, and history; project sources include long-form content and project updates with supported authored discussion. Fetch every supported paginated collection or fail visibly at the bound. Reject partial GraphQL errors, malformed or looping pagination, wrong-resource responses, and oversized source projections. Unsupported coverage is documented rather than invented.

Discovery is restricted to selected project IDs and emits project/issue metadata without bodies. Revision fingerprints include relevant child metadata so new or edited comments and updates can trigger a fresh capture. Discovery caps and provider failures preserve previous checkpoints. Native automatic reads and explicit source inspection share account/projection selection. Explicit stable reader argv avoids a different binding between PATH and daemon invocations.

## Plan

- [x] Confirm live CLI schema and select relevant project metadata without modifying Linear.
- [x] Write failing synthetic reader tests, implement fixed query transport and source projection.
- [x] Write failing bounded metadata discovery tests and implement selected-project discovery.
- [x] Add CLI/provider/source-inspection/doctor wiring and regression tests.
- [x] Document exact coverage, account binding, history limits and setup.
- [x] Run tests, race, vet, cross-platform builds and independent review.
- [ ] Read actual selected sources privately, configure native daemon and queue a bounded historical backfill.
- [ ] Merge, publish with Release Please, verify curl/Homebrew and install the release.

References: https://linear.app/developers/graphql, https://linear.app/developers/pagination, https://linear.app/developers/filtering. The installed CLI's live schema is the field reference; private source data never enters repository fixtures.
