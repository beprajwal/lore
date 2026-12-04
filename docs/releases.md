# Releasing Lore

Lore releases are built from an exact Git tag. The checked-in configuration targets GoReleaser 2.20.3 and the Go toolchain declared in `go.mod`.

## What happens

1. Conventional Commits merged to `main` make Release Please open or update a release PR. It updates `VERSION`, `CHANGELOG.md`, and `.release-please-manifest.json` together.
2. Because Release Please uses the repository's `GITHUB_TOKEN`, its PR events do not start another workflow automatically. `release.yml` explicitly dispatches `ci.yml` on the release PR's branch. Ordinary pull requests still use the normal `pull_request` trigger.
3. Merging the release PR makes Release Please create a draft GitHub release and a `vVERSION` tag. The forced tag permits the first release build while the release is still a draft.
4. The **same workflow** checks out that exact tag, checks that `VERSION` matches it, runs `go vet` and race tests, and builds without CGO. GoReleaser uploads the archives and checksum manifest, then publishes the existing draft. It preserves the Release Please release notes.
5. If `HOMEBREW_TAP_TOKEN` is configured, GoReleaser also updates `Casks/lore.rb` in `beprajwal/homebrew-tap`. Without it, binary releases still publish and the cask is generated locally in the release output. The maintained `beprajwal/homebrew-tap` also has an hourly/manual **Update Lore** workflow: it validates the latest complete stable release and its four archive checksums, then commits the cask using its own repository token. That path needs no cross-repository secret.

Do not rely on a tag-push or `release` event starting a second workflow: GitHub suppresses those events when the default Actions token created them. The explicit release job and PR CI dispatch handle both cases. [Release Please action documentation](https://github.com/googleapis/release-please-action#other-actions-on-release-please-prs)

## One-time repository setup

- Enable GitHub Actions in `beprajwal/lore`.
- In **Settings → Actions → General → Workflow permissions**, enable **Allow GitHub Actions to create and approve pull requests**. GitHub presents PR creation and approval as one setting; Release Please needs PR creation. The workflow never approves or merges its own release PR. Enabling this repository setting is an explicit maintainer action, separate from the checked-in configuration.
- Keep the repository's default token permissions restricted. Each workflow job requests its own permissions: read access for CI, release/PR access for Release Please, `actions: write` for its explicit CI dispatch, and `contents: write` for publishing.
- To automate tap updates, create a fine-grained GitHub token limited to **`beprajwal/homebrew-tap`**, with **Contents: read and write**. Store it as the Actions repository secret **`HOMEBREW_TAP_TOKEN`** in `beprajwal/lore`. Approve any organization policy requirement. The tap must have an initialized default branch.

The default `GITHUB_TOKEN` handles Lore releases and Release Please. The tap credential is used only by the separate cross-repository cask publisher. Never put a token in a committed file or archive.

## Initial release

There are no bootstrap tags required. An empty manifest plus `initial-version: 0.1.0` starts the first release at **v0.1.0**, rather than treating 0.1.0 as an already published release. `VERSION` declares the intended initial version.

Merge a release-worthy Conventional Commit. To explicitly request the initial version, use a commit footer:

```text
feat: prepare the first public Lore release

Release-As: 0.1.0
```

The `Release-As` footer applies to that release's commit history. There is no permanently pinned `release-as` configuration to remove before later releases. Review the generated release PR, wait for **CI**, and merge it. Then watch the **Release** workflow's `publish` job. The default Actions token does not require a separate Release Please PAT.

## Artifacts and installation

Every release contains four `CGO_ENABLED=0` archives:

```text
lore_VERSION_darwin_amd64.tar.gz
lore_VERSION_darwin_arm64.tar.gz
lore_VERSION_linux_amd64.tar.gz
lore_VERSION_linux_arm64.tar.gz
checksums.txt
```

The archive contains the `lore` executable and project documentation. Verify the SHA-256 digest before installing a downloaded archive. For example, after downloading the relevant archive and checksum manifest:

```sh
# Linux
sha256sum --ignore-missing --check checksums.txt

# macOS: extract the relevant archive's checksum line, then verify it.
grep ' lore_0.1.0_darwin_arm64.tar.gz$' checksums.txt | shasum -a 256 --check
```

Homebrew installation uses the generated portable cask:

```sh
brew update
brew install --cask beprajwal/tap/lore
```

Current Homebrew casks support portable `binary` artifacts on both macOS and Linux. GoReleaser's older `brews` formula generator is deprecated; this project uses `homebrew_casks`. Older Homebrew installations may need upgrading before installing a Linux cask. [Homebrew Cask Cookbook](https://docs.brew.sh/Cask-Cookbook#at-least-one-artifact-stanza-is-also-required), [GoReleaser deprecation guidance](https://goreleaser.com/resources/deprecations/#brews)

The binaries are not Apple Developer ID signed or notarized. The cask does not remove macOS quarantine attributes automatically. If Gatekeeper blocks a downloaded binary, inspect its source and checksum and follow macOS's explicit approval flow, or build Lore from source.

## Local validation

From the repository root, with the Go toolchain in `go.mod` and GoReleaser 2.20.3 installed:

```sh
go vet ./...
go test -race ./...
HOMEBREW_TAP_TOKEN= goreleaser check
HOMEBREW_TAP_TOKEN= goreleaser release --snapshot --clean --skip=publish
```

Snapshots work without tags or publishing credentials. They cross-build all four targets into `dist/`, package the archives, and write `checksums.txt`. With no existing Git tags the snapshot version starts at `0.0.0-snapshot`; it does not change the intended first public version. CI runs the same snapshot build and tests the Linux amd64 executable.

## Recovery

- **No release PR:** confirm the repository setting above, workflow permissions, and at least one releasable Conventional Commit. Inspect the Release Please job rather than creating a bootstrap tag. If a CI dispatch failed, run **CI → Run workflow** on the release PR branch.
- **Build or test failure:** fix the issue in a new commit and release it normally. Do not move a public release tag to a different commit.
- **Transient upload failure with an existing draft/tag:** inspect the draft's assets first. If a partial previous attempt left files that conflict with the new upload, remove only those incomplete draft assets after checking their names. Then run **Release → Run workflow** with the existing `vVERSION` tag. Recovery verifies the tag and `VERSION` and repeats the tests; it does not create or move tags. Already published immutable releases cannot have their artifacts replaced.
- **Tap secret missing:** the GitHub release is still usable. Add `HOMEBREW_TAP_TOKEN` for subsequent releases. To catch up the current tap, obtain the generated `lore.rb` from a local matching-tag build, verify its four URLs/checksums against the actual published assets, and commit only that cask to `Casks/lore.rb` in the tap. Do not retag or republish binaries just to update the tap.
- **Tap token expired or denied:** rotate only the tap secret and inspect its repository scope and Contents permission. Check whether release assets finished uploading before deciding which part to retry.

The checked-in infrastructure does not itself enable repository settings, provision secrets, publish tags, or install a service. Those changes happen only through an authorized maintainer action or a subsequent configured release workflow.

## Tap-side release synchronization

The [tap updater](https://github.com/beprajwal/homebrew-tap/blob/main/.github/workflows/update-lore.yml) runs hourly or on manual dispatch. It ignores draft/prerelease versions, rejects incomplete archives, duplicate or invalid checksums, conflicting GitHub asset digests, and version rollback. It atomically regenerates only the Lore cask after validating all four expected platform assets. Failures leave the existing cask intact. The repository token writes only to the tap; no Lore credential is copied to another repository.

After a new Lore release publishes, dispatch **Update Lore** in the tap to make it immediately available, or allow the next scheduled run. GitHub schedule delays and public API limits can postpone an update; inspect the workflow and retry after the service recovers. The direct checksum-verifying installer remains usable from the published release independently of Homebrew synchronization.
