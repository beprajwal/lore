# Direct Slack connection

Lore authenticates directly with Slack and reads selected channels locally. It does not use ChatGPT's Slack connection. A workspace-owned Slack app supplies read-only **user** permissions; no bot identity or posting permission is needed.

## Register the app once

1. Run `lore slack manifest` to obtain the app manifest.
2. Open https://api.slack.com/apps and choose **Create New App → From a manifest**. Select your workspace and paste the manifest. It requests public/private channel metadata and history: `channels:read`, `channels:history`, `groups:read`, `groups:history`. It does not request DMs, posting, reactions, or files.
3. Review the app settings. PKCE is enabled and the registered callback is `http://localhost:8765/slack/callback`. Slack documents PKCE as a one-way app setting; use a dedicated Lore app.
4. Copy the public **Client ID** from **Basic Information**. No client secret is required. Workspace policy may require administrator approval before authorization succeeds.

## Authorize locally

```sh
lore slack login --client-id YOUR_CLIENT_ID --workspace-url https://your-workspace.slack.com
```

Open the printed URL in your browser, review the read-only grant, and approve it for the intended workspace. Keep the command running until the callback completes. The listener binds IPv4 loopback and expires after ten minutes. A state mismatch or different returned workspace is rejected.

Credentials are stored privately at `~/lore/providers/slack/credentials.json`. They are excluded from config, records, citations, and command output. The daemon refreshes expiring tokens using a serialized refresh and atomic credential replacement. Slack may require a fresh login if authorization expires or is revoked. Do not paste credentials into a chat or check them into a repository.

```sh
lore slack status
lore slack channels
```

Status reports local credential metadata, rather than proving current provider availability. Listing channels performs a read-only Slack request and returns names and IDs to select the connector's scope.

## Select channels for the daemon

Add a connector to `~/lore/config.json` using the exact IDs selected from `slack channels`. Use an absolute credential path; `~` is not expanded inside JSON.

```json
{
  "id": "slack-project",
  "provider": "slack",
  "workspace": "work",
  "project": "project-name",
  "intervalMs": 3600000,
  "maxCaptures": 5,
  "baseline": true,
  "readerOptions": {
    "credentialFile": "/Users/you/lore/providers/slack/credentials.json"
  },
  "options": {
    "workspaceURL": "https://your-workspace.slack.com",
    "channels": ["C0123456789"],
    "oldest": "1793491200.000000",
    "maxPages": 20,
    "limit": 100
  }
}
```

Run `lore sync --connector slack-project --baseline` before restarting the daemon. A baseline records metadata without importing historical message bodies. Use explicit, bounded historical imports separately. Discovery refuses partial scans; exceeding pagination limits is a visible failure. Slack's authorization covers the granted channel classes, while Lore's connector allowlist determines which channels it polls. A manually requested source can still use your granted permissions.

Existing `LORE_SLACK_TOKEN`, `SLACK_TOKEN`, or an explicit `tokenEnv` remain supported. A configured credential file never silently falls back to an environment token. Do not combine `tokenEnv` and `credentialFile` in one provider access configuration.

Official references: [Slack PKCE](https://docs.slack.dev/authentication/using-pkce/), [OAuth flow](https://docs.slack.dev/authentication/installing-with-oauth/), [app manifests](https://docs.slack.dev/reference/app-manifest/).
