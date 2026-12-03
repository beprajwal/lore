#!/bin/sh
# Install a checksum-verified native Lore release without sudo.
set -eu

fail() { printf 'lore install: %s\n' "$*" >&2; exit 1; }
for tool in curl tar awk mktemp sed grep uname; do command -v "$tool" >/dev/null 2>&1 || fail "required command not found: $tool"; done
case "$(uname -s)" in Darwin) release_os=darwin ;; Linux) release_os=linux ;; *) fail "unsupported OS (supported: macOS and Linux)" ;; esac
case "$(uname -m)" in arm64|aarch64) release_arch=arm64 ;; amd64|x86_64) release_arch=amd64 ;; *) fail "unsupported architecture (supported: amd64 and arm64)" ;; esac
if command -v sha256sum >/dev/null 2>&1; then hash_tool=sha256sum
elif command -v shasum >/dev/null 2>&1; then hash_tool=shasum
else fail "SHA256 verification requires sha256sum or shasum"; fi

tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/lore-install.XXXXXXXX")
stage_file=
cleanup() { rm -rf "$tmp_dir"; if [ -n "$stage_file" ]; then rm -f "$stage_file"; fi; }
trap cleanup 0
trap 'exit 1' HUP INT TERM
fetch() { curl --proto '=https' --tlsv1.2 -fsSL --retry 3 -o "$2" "$1"; }
release_version=${LORE_VERSION:-}
if [ -z "$release_version" ]; then
  fetch 'https://api.github.com/repos/beprajwal/lore/releases/latest' "$tmp_dir/latest.json" || fail "unable to resolve the latest release"
  release_version=$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$tmp_dir/latest.json")
fi
# Keep tags and archive names as data; reject path components and shell syntax.
case "$release_version" in *[!0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-]*) fail "invalid release version: $release_version" ;; esac
printf '%s\n' "$release_version" | LC_ALL=C grep -Eq '^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$' || fail "invalid release version: $release_version"
release_version=${release_version#v}
archive="lore_${release_version}_${release_os}_${release_arch}.tar.gz"
release_url="https://github.com/beprajwal/lore/releases/download/v${release_version}"
fetch "$release_url/checksums.txt" "$tmp_dir/checksums.txt" || fail "unable to download mandatory checksums.txt"
expected=$(awk -v file="$archive" '$2 == file || $2 == "*" file { count++; hash=$1 } END { if (count != 1 || length(hash) != 64 || hash !~ /^[[:xdigit:]]+$/) exit 1; print tolower(hash) }' "$tmp_dir/checksums.txt") || fail "missing or ambiguous SHA256 checksum for $archive"
fetch "$release_url/$archive" "$tmp_dir/$archive" || fail "unable to download $archive"
if [ "$hash_tool" = sha256sum ]; then actual=$(sha256sum "$tmp_dir/$archive" | awk '{print tolower($1)}')
else actual=$(shasum -a 256 "$tmp_dir/$archive" | awk '{print tolower($1)}'); fi
[ "$actual" = "$expected" ] || fail "SHA256 checksum mismatch for $archive; existing installation untouched"
mkdir "$tmp_dir/unpack"
tar -xzf "$tmp_dir/$archive" -C "$tmp_dir/unpack" lore || fail "release archive does not contain lore"
[ -f "$tmp_dir/unpack/lore" ] && [ ! -L "$tmp_dir/unpack/lore" ] || fail "release lore entry is not a regular file"
install_dir=${LORE_INSTALL_DIR:-"$HOME/.local/bin"}
[ ! -d "$install_dir/lore" ] && [ ! -L "$install_dir/lore" ] || fail "refusing to replace a directory or symlink at $install_dir/lore"
mkdir -p "$install_dir"
stage_file=$(mktemp "$install_dir/.lore-install.XXXXXXXX")
cat "$tmp_dir/unpack/lore" > "$stage_file"
chmod 755 "$stage_file"
mv -f "$stage_file" "$install_dir/lore"
stage_file=
printf 'Installed Lore %s to %s/lore\n' "$release_version" "$install_dir"
printf 'Ensure %s is in PATH, then run: lore --version\n' "$install_dir"
