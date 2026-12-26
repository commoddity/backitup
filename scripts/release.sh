#!/usr/bin/env bash
# Creates the next annotated vMAJOR.MINOR.PATCH tag and pushes it, which starts
# the release workflow. Usage: scripts/release.sh patch|minor
set -euo pipefail

kind="${1:?usage: scripts/release.sh patch|minor}"
case "${kind}" in
patch | minor) ;;
*)
  echo "usage: scripts/release.sh patch|minor" >&2
  exit 2
  ;;
esac

root="$(git rev-parse --show-toplevel)"
cd "${root}"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "release: working tree is dirty; commit or stash first" >&2
  exit 1
fi

latest="$(git tag -l 'v[0-9]*.[0-9]*.[0-9]*' --sort=-v:refname | head -n1)"
if [[ -z "${latest}" ]]; then
  latest="v0.0.0"
fi

if [[ ! "${latest}" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  echo "release: latest tag ${latest} is not vMAJOR.MINOR.PATCH" >&2
  exit 1
fi

major="${BASH_REMATCH[1]}"
minor="${BASH_REMATCH[2]}"
patch="${BASH_REMATCH[3]}"

case "${kind}" in
patch)
  patch=$((patch + 1))
  ;;
minor)
  minor=$((minor + 1))
  patch=0
  ;;
esac

next="v${major}.${minor}.${patch}"
if git rev-parse -q --verify "refs/tags/${next}" >/dev/null; then
  echo "release: tag ${next} already exists" >&2
  exit 1
fi

echo "release: ${latest} -> ${next}"
git tag -a "${next}" -m "${next}"
git push origin "${next}"
