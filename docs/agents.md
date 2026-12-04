# Native agent integration

Lore connects to Codex (`cx`), Claude Code (`cc`), and Antigravity (`agy`) through their native SessionStart and Stop hooks. Existing shell aliases keep their normal behavior. Hooks retrieve context on start and enqueue actual conversation messages on stop; extraction runs separately in the Lore worker. They never request that an agent continue or block it when capture fails.

Install an explicit binding to a Lore workspace and one or more repository roots:

```sh
lore --home "$HOME/lore" agent install --agent codex --workspace work --root "$HOME/projects/example"
lore --home "$HOME/lore" agent install --agent claude --workspace work --root "$HOME/projects/example"
lore --home "$HOME/lore" agent install --agent antigravity --workspace work --root "$HOME/projects/example"
```

Add `--project <name>` to constrain retrieval and capture to that project; otherwise the workspace is used. Repeat `--root` to allow multiple repositories in the same binding. Directories outside those roots are skipped. Roots include their subdirectories and are compared as canonical filesystem paths, not substring matches. Reinstalling replaces Lore's binding for that agent, while retaining other hooks. Use `--executable /absolute/path/to/lore` when the currently running binary will move. `--config /absolute/path/to/settings.json` stages or updates a specific settings file instead of the native default. Installation writes a private backup before changing an existing file and refuses malformed settings or symlink destinations.

Native default locations:

| Agent | Settings | Configuration shape |
| --- | --- | --- |
| Codex | `$CODEX_HOME/hooks.json`, otherwise `~/.codex/hooks.json` | `hooks.SessionStart` and `hooks.Stop` matcher groups |
| Claude Code | `~/.claude/settings.json` | `hooks.SessionStart` and `hooks.Stop` matcher groups |
| Antigravity | `~/.gemini/config/hooks.json` | Named `lore` definition with direct SessionStart and Stop handlers |

Restart the agent after installation. Inspect its native hooks/settings UI and complete any native trust review. Lore does not bypass hook trust. Antigravity's `/hooks` command lists loaded hooks. `lore agent status --agent codex` reports configuration presence, not proof of native trust or a live integration. Antigravity does not load hooks from `~/.gemini/antigravity-cli/settings.json`.

Startup context includes pending, processing and failed capture counts, connector failures, and active hook diagnostics. These warnings describe gaps in the last published knowledge; they do not cause a provider crawl or model invocation. `lore agent status --agent codex` and `lore doctor --json` show recent hook attempts, the last successful attempt, and sanitized failure labels. A successful attempt clears its active error while retaining the failure count and last failure time. Diagnostics contain no native payload, transcript text, raw error or transcript path, and retain at most 128 agent/event/workspace/project bindings. Settings presence alone still does not establish native trust or prove a hook has run.

## Capture and provenance

Codex reads `response_item` user/assistant messages and verifies `session_meta.cwd`. Claude reads native user/assistant message content, ignores tool results and sidechains, and verifies recorded cwd. Antigravity reads native `USER_INPUT`/`USER_EXPLICIT` and `PLANNER_RESPONSE`/`MODEL` entries; its native log lacks cwd, so the hook binds its cwd into the reader arguments. System messages, summaries, tools, and duplicate event renderings are excluded. Assistant statements remain assistant statements; they do not become evidence of user acceptance.

Stop captures a completed JSONL byte range. Each projected message identifies its role, checked working directory, and exact absolute byte offset in the native file. A capture beginning at byte zero labels lines as `line`; an incremental capture labels them as `range line`, counted from the start of that captured range. These incremental line numbers are not absolute file line numbers. CRLF bytes count toward the original byte offsets.

A private per-session process lock serializes enqueue and checkpoint updates. Hooks bind each queued range to the native file's inode and a SHA-256 hash of its raw bytes using `--expected-inode` and `--raw-hash`. The deferred reader verifies both before projecting messages. Later appends leave an earlier captured range valid; replacing the file or changing captured bytes makes that queued range fail visibly. The cursor advances only after a durable queue receipt. Worker failures retain the queued range for retry, and repeated unchanged stops are skipped. Incomplete trailing lines wait for a subsequent stop. A changed inode, detected truncation, or changed stored range/prefix hash resets the next capture's cursor.

Sources retain references and bounded evidence; Lore does not copy original transcript files into the knowledge store. Reference durability therefore depends on the provider retaining the native file. Deleting or rewriting it can make an old range unavailable. Unknown formats, missing scope, oversized projections, and unavailable ranges fail visibly rather than being interpreted as summaries.

The reader command accepts a normal SourceInput JSON object on stdin and returns `{content,title,revision}`:

```sh
printf '%s\n' '{"kind":"session","resource":"/absolute/native-session.jsonl"}' | \
  lore agent read --agent codex --root /absolute/repo --from-offset 0 --to-offset 12345
```

The byte bounds must fall on completed JSONL line boundaries. Without bounds, the reader uses the completed portion of the native file. Each raw capture window is limited to 64 MiB, independently of the total file size; a larger new window is rejected before enqueue and leaves the cursor unchanged. Individual JSONL lines are bounded to 8 MiB. Hook payloads allow up to 1 MiB of metadata, and the projected source uses Lore's 2 MiB limit. Inspect queued failures with `status` and requeue them with `retry` after resolving the cause.

## Native Codex extraction

Configure the extractor command as the installed Lore executable followed by `extract-codex`. `LORE_CODEX_MODEL` or an explicit model option overrides the model in `$CODEX_HOME/config.toml`. Lore reads only model/provider configuration, never authentication files. Codex uses its existing authentication. Missing model configuration is an error rather than an implicit fallback. The native adapter currently requires the OpenAI provider.

Each extraction runs in a private ephemeral directory with a strict JSON schema, ignored user configuration and rules, a read-only sandbox, disabled shell/image/web facilities and hooks, and a five-minute deadline. Source text is serialized as untrusted data. `LORE_EXTRACTOR=1` suppresses Lore hooks in child extraction processes as a second recursion guard. Temporary schema and output files are removed when the command finishes. Model failures expose bounded generic diagnostics rather than source content or authentication material.

Verified against Codex CLI 0.173.0 and Antigravity CLI 1.5.14. Native transcript formats can change; fixtures cover the supported shapes and unrecognized formats fail closed. Protocol references: [Codex hooks](https://learn.chatgpt.com/docs/hooks), [Claude Code hooks](https://code.claude.com/docs/en/hooks), and [Antigravity hooks](https://antigravity.google/docs/hooks).
