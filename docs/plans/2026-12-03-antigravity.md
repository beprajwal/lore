# Antigravity implementation plan

**Goal:** install four current-format Antigravity slash commands through the existing agent installer.

- [ ] Add failing installer regressions for skill names, layout, canonical descriptions and instructions, launcher substitution and symlink guards.
- [ ] Extend agent validation/help and native file mapping. Render canonical prompts as valid named skills and link shared Lore instructions without duplicate prompt files.
- [ ] Document project/global destinations, invocation and reload behavior.
- [ ] Run focused and full CLI tests, vet/formatting and a built-binary installation smoke test. Review the diff.
- [ ] Commit, integrate and push; publish updated installable binaries through the existing release process and refresh the initial tap entry using actual archive hashes if the automation credential is still absent.
