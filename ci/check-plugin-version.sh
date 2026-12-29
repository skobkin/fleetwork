#!/bin/sh
# Fails unless both plugin manifests carry the version of the release tag.
# Usage: ci/check-plugin-version.sh v1.2.3
set -eu

tag=${1:?usage: check-plugin-version.sh <tag>}
version=${tag#v}
cd "$(dirname "$0")/.."

status=0
for manifest in plugin/.claude-plugin/plugin.json plugin/.codex-plugin/plugin.json; do
    found=$(sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$manifest")
    if [ "$found" != "$version" ]; then
        echo "$manifest has version '$found', but the tag $tag needs '$version'" >&2
        status=1
    fi
done
exit $status
