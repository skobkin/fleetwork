#!/bin/sh
# Fails unless the tag is X.Y.Z.
# Usage: ci/check-release-tag.sh 1.2.3
set -eu

tag=${1:?usage: check-release-tag.sh <tag>}

if ! printf '%s\n' "$tag" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+'; then
    echo "'$tag' can't be released: a release tag is X.Y.Z, without a leading v or a suffix" >&2
    exit 1
fi
