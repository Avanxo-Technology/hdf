#!/bin/sh
# Installs hdf from a GitHub release, without Go:
#
#   curl -fsSL https://raw.githubusercontent.com/Avanxo-Technology/hdf/main/install.sh | sh
#
# It downloads the archive for this system, checks it against the release's
# checksums.txt, puts bin/, adapters/ and plugins/ into ~/.config/hdf, and
# installs again the organization packs added with `hdf org add`. It keeps
# everything else in that folder (packs, projects, infrastructure keys).
#
# Settings (environment):
#   HDF_VERSION      a release tag such as v0.1.0 (default: the latest)
#   HDF_CONFIG_DIR   where hdf lives (default: ~/.config/hdf)
#   HDF_RELEASE_URL  the folder with the release files (default: GitHub's)
set -eu

REPO=Avanxo-Technology/hdf
DEST=${HDF_CONFIG_DIR:-$HOME/.config/hdf}

fail() { echo "install.sh: $*" >&2; exit 1; }

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "hdf runs on macOS and Linux; this is $(uname -s)" ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) fail "hdf runs on arm64 and amd64; this is $(uname -m)" ;;
esac
for c in curl tar; do command -v "$c" >/dev/null || fail "$c is missing"; done
if command -v sha256sum >/dev/null; then sum=sha256sum
elif command -v shasum >/dev/null; then sum="shasum -a 256"
else fail "sha256sum or shasum is missing"; fi

if [ -n "${HDF_RELEASE_URL:-}" ]; then url=$HDF_RELEASE_URL
elif [ -n "${HDF_VERSION:-}" ]; then url="https://github.com/$REPO/releases/download/$HDF_VERSION"
else url="https://github.com/$REPO/releases/latest/download"; fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/checksums.txt" "$url/checksums.txt" || fail "cannot download $url/checksums.txt"
file=$(awk -v s="-$os-$arch.tar.gz" 'substr($2, length($2) - length(s) + 1) == s { print $2 }' "$tmp/checksums.txt")
[ -n "$file" ] || fail "the release has no archive for $os-$arch"
case "$file" in hdf-*-"$os-$arch".tar.gz) ;; *) fail "unexpected file name $file in checksums.txt" ;; esac
echo "hdf: downloading $file"
curl -fsSL -o "$tmp/$file" "$url/$file" || fail "cannot download $url/$file"
(cd "$tmp" && grep "  $file\$" checksums.txt | $sum -c - >/dev/null) || fail "$file does not match checksums.txt"

mkdir -p "$tmp/new"
tar -xzf "$tmp/$file" -C "$tmp/new"
for d in bin adapters plugins; do [ -d "$tmp/new/$d" ] || fail "$file has no $d/"; done

# Replace bin/, adapters/ and plugins/; the old ones come back if a step fails.
mkdir -p "$DEST"
old="$DEST/.old.$$"
mkdir "$old"
restore() {
  for d in bin adapters plugins; do
    if [ -e "$old/$d" ]; then rm -rf "${DEST:?}/$d"; mv "$old/$d" "$DEST/$d"; fi
  done
  rm -rf "$old"
}
for d in bin adapters plugins; do
  if [ -e "$DEST/$d" ]; then mv "$DEST/$d" "$old/$d"; fi
  mv "$tmp/new/$d" "$DEST/$d"
done
if ! HDF_CONFIG_DIR="$DEST" "$DEST/bin/hdf" org sync; then
  restore
  fail "the organization packs did not install again; the previous hdf stays"
fi
rm -rf "$old"

echo "hdf $(cat "$tmp/new/VERSION" 2>/dev/null || echo) installed in $DEST/bin"
case ":$PATH:" in
  *":$DEST/bin:"*) ;;
  *) echo "Add it to PATH in your shell file: export PATH=\"$DEST/bin:\$PATH\"" ;;
esac
# The container engine belongs to this machine: hdf keeps the one it finds
# in PATH, or says how to choose one. It never stops the install.
HDF_CONFIG_DIR="$DEST" "$DEST/bin/hdf" engine </dev/null || true
echo "Then: hdf doctor"
