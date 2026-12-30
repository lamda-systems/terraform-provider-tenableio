#!/usr/bin/env bash
#
# Decide which version to release from the checked-out commit. Prints
# skip=, tag= and latest_tag= lines for $GITHUB_OUTPUT; messages go to stderr.
#
#   REQUESTED_VERSION  version to release as is, with or without the leading v.
#                      Empty: work it out.
#   REF_NAME           branch being released
#   DEFAULT_BRANCH     branch whose releases are stable
#   SKIP_IF_RELEASED   true: skip, rather than fail, when an automatic version is
#                      asked for a commit that already has a stable release
#
# The automatic version bumps the last stable one: "major/" and "minor/" bump
# those components, anything else the patch. On the default branch they are looked
# for in the commit subject, on any other in the branch name. A branch other than
# the default one gets a numbered beta, because a stable release of unmerged work
# would reach every user and take the version the merge is going to need.

set -euo pipefail

fail() { echo "::error::$*" >&2; exit 1; }

REQUESTED_VERSION="${REQUESTED_VERSION:-}"
: "${REF_NAME:?}" "${DEFAULT_BRANCH:?}"

# Pre-releases never count as the last version.
latest="$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' 2>/dev/null || echo v0.0.0)"

if [[ -n "$REQUESTED_VERSION" ]]; then
  tag="v${REQUESTED_VERSION#v}"
  number='(0|[1-9][0-9]*)'
  [[ "$tag" =~ ^v$number\.$number\.$number(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] ||
    fail "'$REQUESTED_VERSION' is not a version such as 0.7.0 or 0.7.0-beta.1"
  if [[ "$tag" != *-* && "$REF_NAME" != "$DEFAULT_BRANCH" ]]; then
    echo "::warning::$tag is a stable version released from $REF_NAME, not from $DEFAULT_BRANCH" >&2
  fi
else
  if [[ "$REF_NAME" == "$DEFAULT_BRANCH" ]]; then
    released="$(git tag --points-at HEAD --list 'v[0-9]*' | grep -v -- - | tail -1 || true)"
    if [[ -n "$released" ]]; then
      if [[ "${SKIP_IF_RELEASED:-}" == true ]]; then
        echo "This commit is already released as $released" >&2
        printf 'skip=true\ntag=\nlatest_tag=%s\n' "$latest"
        exit 0
      fi
      fail "This commit is already released as $released. Give a version to release it again."
    fi
    source="$(git log -1 --pretty=%s)"
  else
    source="$REF_NAME"
  fi

  IFS=. read -r major minor patch <<< "${latest#v}"
  shopt -s nocasematch
  if [[ "$source" == *major/* ]]; then
    tag="v$((major + 1)).0.0"
  elif [[ "$source" == *minor/* ]]; then
    tag="v$major.$((minor + 1)).0"
  else
    tag="v$major.$minor.$((patch + 1))"
  fi
  shopt -u nocasematch

  if [[ "$REF_NAME" != "$DEFAULT_BRANCH" ]]; then
    last="$(git tag --list "$tag-beta.*" | sed 's/.*-beta\.//' | grep -xE '[0-9]+' | sort -n | tail -1 || true)"
    tag="$tag-beta.$((${last:-0} + 1))"
  fi
fi

if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  fail "$tag already exists. A published version cannot be replaced, so release a new one."
fi

echo "Releasing $tag from $REF_NAME (last stable release: $latest)" >&2
printf 'skip=false\ntag=%s\nlatest_tag=%s\n' "$tag" "$latest"
