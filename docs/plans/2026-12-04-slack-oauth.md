# Direct Slack OAuth

User approved direct OAuth for Lore, local credentials, and read access. Lore must operate independently of ChatGPT and without a bot or posting permissions.

## Design

Use a workspace-owned Slack app configured as a public PKCE client. Request only user scopes `channels:read`, `channels:history`, `groups:read`, and `groups:history`. Authenticate through Slack in the user's browser and receive the authorization code on `http://localhost:8765/slack/callback`. Validate state and the returned workspace before storing credentials. No hosted callback or client secret is needed.

Credentials live outside config and knowledge under `~/lore/providers/slack/credentials.json`, with private directory/file permissions, atomic writes, symlink refusal, bounded requests, sanitized errors, and serialized refresh-token rotation. Provider options contain only the credential file path. Existing explicit environment tokens remain supported. A file-bound account must match the source workspace and never silently fall back to another account.

`lore slack login --client-id ID --workspace-url URL` prints a browser authorization URL and waits for the callback. `slack status` prints account metadata without secrets; `slack channels` lists accessible channel metadata for selecting connector scope. A selected connector baselines metadata before polling; historical backfill remains explicit and bounded.

Slack app creation and its final permission grant occur in Slack's official UI. Native review/consent is preserved. Lack of workspace admin approval is reported honestly.

## Implementation plan

- [x] Add failing synthetic tests for OAuth PKCE/state/workspace binding, private credential storage and refresh.
- [x] Implement native auth library in `internal/lore/slack_auth.go`.
- [x] Add failing provider tests for file credentials, account mismatch and no fallback; wire `credentialFile` into readers/discovery.
- [x] Add login/status/channels CLI and safe metadata output.
- [x] Add Slack app manifest and document direct setup.
- [x] Run focused tests, full tests, race, vet; independently review auth changes.
- [ ] Create/configure app in Zen, complete Slack grant, validate selected read-only capture and local daemon.
- [ ] Commit/merge and publish through Release Please; install verified release.

Official references: https://docs.slack.dev/authentication/using-pkce/ and https://docs.slack.dev/authentication/installing-with-oauth/.

Review additionally covered immutable account identity at a reused credential path and durable refresh-token rotation before an identity-check retry. Live browser authorization remains a user consent step; synthetic tests do not establish an installed workspace grant.
