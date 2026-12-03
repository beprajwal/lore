# Antigravity commands

Approved scope: support `install-agent --agent antigravity` using current Antigravity skill-based slash commands. Retain the existing explicit-destination convention: `--dest` is the configuration root, such as a project's `.agents` directory or global `~/.gemini/config`. Stage first; no live agent configuration changes are required during development.

Install the standalone executable at `bin/lore`, shared guidance at `skills/lore/SKILL.md`, and four command skills at `skills/lore-{context,remember,capture,history}/SKILL.md`. Each command skill declares its matching name and retains its canonical command description and instructions, with the installed launcher rendered and the shared skill linked relative to the command skill. Use user-provided invocation details directly instead of relying on another agent's argument-substitution syntax. All files remain guarded against symlinks and running-executable overwrite.

Reuse canonical command assets at install time rather than maintain duplicate prompts. Existing agent outputs stay unchanged. Test all four skill manifests/bodies, shared references, installed executable independence and guard failures. Document slash invocation and reload instructions; actual Antigravity UI discovery remains outside automated validation.

References: [current skills](https://antigravity.google/docs/skills/), [workflow migration](https://antigravity.google/docs/migration/workflows-to-skills/).
