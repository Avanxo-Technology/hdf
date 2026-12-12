#!/usr/bin/env bash
# Builds the tracker adapters (protocol hdf-tracker/v1) into DEST, one folder
# per system: DEST/<os>-<arch>/hdf-tracker-<name>. The host's folder serves
# hdf on this machine; the linux ones are mounted read-only in agent
# containers. Adapters come from this CLI (cmd/hdf-tracker-*); organization
# packs add theirs after this (hdf org).
#
#   scripts/build-adapters.sh DEST
set -euo pipefail

DEST=${1:?usage: scripts/build-adapters.sh DEST}
CLI=$(cd "$(dirname "$0")/.." && pwd)
HOST="$(go env GOOS)-$(go env GOARCH)"
LDFLAGS="-s -w"

mkdir -p "$(dirname "$DEST")"
tmp=$(mktemp -d "$(dirname "$DEST")/.adapters.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# build NAME MODULE_DIR PACKAGE
build() {
  local name=$1 dir=$2 pkg=$3
  case "$name" in *[!a-z0-9-]*|"") echo "build-adapters: bad adapter name $name" >&2; exit 1 ;; esac
  for sys in "$HOST" linux-arm64 linux-amd64; do
    mkdir -p "$tmp/$sys"
    (cd "$dir" && GOOS=${sys%-*} GOARCH=${sys#*-} CGO_ENABLED=0 \
      go build -trimpath -ldflags "$LDFLAGS" -o "$tmp/$sys/hdf-tracker-$name" "$pkg")
  done
  echo "  $name ($dir)"
}

echo "adapters:"
for d in "$CLI"/cmd/hdf-tracker-*/; do
  [ -d "$d" ] || continue
  n=$(basename "$d"); build "${n#hdf-tracker-}" "$CLI" "./cmd/$n"
done
chmod -R a+rX "$tmp"

old=""
if [ -e "$DEST" ]; then old="$DEST.old.$$"; mv "$DEST" "$old"; fi
mv "$tmp" "$DEST"
trap - EXIT
[ -n "$old" ] && rm -rf "$old"
echo "in $DEST"
