#!/usr/bin/env bash
# Builds the release files of hdf into OUT: one archive per system that hdf
# runs on (hdf-VERSION-OS-ARCH.tar.gz) and checksums.txt. An archive holds
# what make install puts in ~/.config/hdf, for a machine without Go:
#   bin/       hdf for the system, and hdf-linux-arm64 and -amd64 for the
#              agent containers
#   adapters/  the tracker adapters of this repository, for the system and
#              the containers' Linux
#   plugins/   the plugins of the marketplace (the pinned HDF core, hdf-tools)
#   VERSION
# install.sh at the repository's root downloads and installs one.
#
#   scripts/release.sh VERSION OUT
set -euo pipefail

VERSION=${1:?usage: scripts/release.sh VERSION OUT}
OUT=${2:?usage: scripts/release.sh VERSION OUT}
CLI=$(cd "$(dirname "$0")/.." && pwd)
SYSTEMS="darwin-arm64 darwin-amd64 linux-arm64 linux-amd64"
LDFLAGS="-s -w -X main.version=$VERSION"

mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# build SYSTEM OUTPUT PACKAGE [LDFLAGS]
build() {
  (cd "$CLI" && GOOS=${1%-*} GOARCH=${1#*-} CGO_ENABLED=0 \
    go build -trimpath -ldflags "${4:-$LDFLAGS}" -o "$2" "$3")
}

for sys in $SYSTEMS; do
  mkdir -p "$work/all/bin" "$work/all/adapters/$sys"
  build "$sys" "$work/all/bin/hdf-$sys" .
  for d in "$CLI"/cmd/hdf-tracker-*/; do
    n=$(basename "$d")
    build "$sys" "$work/all/adapters/$sys/$n" "./cmd/$n" "-s -w"
  done
done
"$CLI/scripts/stage-plugins.sh" "$work/all/plugins"

for sys in $SYSTEMS; do
  root="$work/$sys"
  mkdir -p "$root/bin" "$root/adapters"
  install -m 0755 "$work/all/bin/hdf-$sys" "$root/bin/hdf"
  install -m 0755 "$work/all/bin/hdf-linux-arm64" "$work/all/bin/hdf-linux-amd64" "$root/bin/"
  for a in "$sys" linux-arm64 linux-amd64; do
    [ -d "$root/adapters/$a" ] || cp -R "$work/all/adapters/$a" "$root/adapters/$a"
  done
  cp -R "$work/all/plugins" "$root/plugins"
  echo "$VERSION" > "$root/VERSION"
  chmod -R a+rX "$root"
  tar -C "$root" -czf "$OUT/hdf-$VERSION-$sys.tar.gz" .
done

sum="shasum -a 256"
if command -v sha256sum >/dev/null; then sum=sha256sum; fi
(cd "$OUT" && $sum hdf-"$VERSION"-*.tar.gz > checksums.txt)
ls -l "$OUT"
