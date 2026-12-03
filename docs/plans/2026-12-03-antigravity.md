# Antigravity implementation plan

**Goal:** install four current-format Antigravity slash commands through the existing agent installer.

- [x] Add failing installer regressions for skill names, layout, canonical descriptions and instructions, launcher substitution and symlink guards.
- [x] Extend agent validation/help and native file mapping. Render canonical prompts as valid named skills and link shared Lore instructions without duplicate prompt files.
- [x] Document project/global destinations, invocation and reload behavior.
- [x] Run focused and full CLI tests, vet/formatting and a built-binary installation smoke test. Review the diff.
- [x] Commit, integrate and push; publish updated installable binaries through the existing release process and refresh the initial tap entry using actual archive hashes if the automation credential is still absent.

Delivered in v0.2.0. Local race tests, independent installer review, Linux/macOS release-PR CI and tagged publication passed. The released binary was installed into a temporary directory and generated all four named Antigravity skills with resolved launcher/shared-skill references. Homebrew was updated using checksums matched to the four published GitHub asset digests. The live Antigravity UI was not exercised.
