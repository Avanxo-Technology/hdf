#!/usr/bin/env bash
# Puts the plugins of this repository's marketplace in DEST, for agent
# containers to mount read-only: the plugins in this repository (relative
# sources) and the HDF core at the commit the marketplace pins. The agent's
# GitHub token reaches only its own project, so the container cannot fetch
# them itself. Organization packs add their plugins after this (hdf org).
#
#   scripts/stage-plugins.sh DEST
set -euo pipefail

DEST=${1:?usage: scripts/stage-plugins.sh DEST}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
MARKET=$ROOT/.claude-plugin/marketplace.json

mkdir -p "$(dirname "$DEST")"
tmp=$(mktemp -d "$(dirname "$DEST")/.plugins.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# One line per plugin: NAME local PATH, or NAME github REPO SHA.
python3 -c '
import json, sys
for p in json.load(open(sys.argv[1]))["plugins"]:
    s = p["source"]
    if isinstance(s, str):
        print(p["name"], "local", s)
    elif s.get("source") == "github":
        print(p["name"], "github", s["repo"], s["sha"])
    else:
        sys.exit("stage-plugins: %s: source %s is not supported" % (p["name"], s.get("source")))
' "$MARKET" > "$tmp/.list"

: > "$tmp/VERSIONS"
here=$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)
while read -r name kind a b; do
  case "$name" in *[!a-z0-9-]*|"") echo "stage-plugins: bad plugin name $name" >&2; exit 1 ;; esac
  case "$kind" in
    local)
      case "$a" in ./*) ;; *) echo "stage-plugins: $name: source must start with ./" >&2; exit 1 ;; esac
      cp -R "$ROOT/${a#./}" "$tmp/$name"
      echo "$name $here" >> "$tmp/VERSIONS" ;;
    github)
      case "$b" in *[!0-9a-f]*|"") echo "stage-plugins: bad pin for $name: $b" >&2; exit 1 ;; esac
      case "$a" in *[!A-Za-z0-9._/-]*|"") echo "stage-plugins: bad repo for $name: $a" >&2; exit 1 ;; esac
      git init -q "$tmp/src"
      git -C "$tmp/src" fetch -q --depth 1 "https://github.com/$a.git" "$b"
      git -C "$tmp/src" -c advice.detachedHead=false checkout -q FETCH_HEAD
      [ "$(git -C "$tmp/src" rev-parse HEAD)" = "$b" ] || { echo "stage-plugins: fetched commit differs from the pin" >&2; exit 1; }
      rm -rf "$tmp/src/.git"
      mv "$tmp/src" "$tmp/$name"
      echo "$name $a@$b" >> "$tmp/VERSIONS" ;;
  esac
  [ -f "$tmp/$name/.claude-plugin/plugin.json" ] || { echo "stage-plugins: $name has no .claude-plugin/plugin.json" >&2; exit 1; }
done < "$tmp/.list"
rm "$tmp/.list"
chmod -R a+rX "$tmp"

old=""
if [ -e "$DEST" ]; then old="$DEST.old.$$"; mv "$DEST" "$old"; fi
mv "$tmp" "$DEST"
trap - EXIT
[ -n "$old" ] && rm -rf "$old"
echo "plugins in $DEST:"
sed 's/^/  /' "$DEST/VERSIONS"
