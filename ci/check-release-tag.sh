#!/bin/sh
# Fails unless the tag is X.Y.Z and both plugin manifests carry that version.
# Usage: ci/check-release-tag.sh 1.2.3
set -eu

tag=${1:?usage: check-release-tag.sh <tag>}
cd "$(dirname "$0")/.."

if ! printf '%s\n' "$tag" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+'; then
    echo "'$tag' can't be released: a release tag is X.Y.Z, without a leading v or a suffix" >&2
    exit 1
fi

status=0
for manifest in plugin/.claude-plugin/plugin.json plugin/.codex-plugin/plugin.json; do
    found=$(sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$manifest")
    if [ "$found" != "$tag" ]; then
        echo "$manifest has version '$found', but the tag is '$tag'" >&2
        status=1
    fi
done
exit $status
