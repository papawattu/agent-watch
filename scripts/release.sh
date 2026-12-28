#!/usr/bin/env bash
# Release aw: check, test, tag, build, push the tag, and make the GitHub release (D230).
# Usage: make release VERSION=vX.Y.Z [DRY_RUN=1]. DRY_RUN prints the steps and changes nothing.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-} dry=${DRY_RUN:-}

refuse() { echo "release: $*" >&2; exit 1; }

checkout() { # a clean main
	[ "$(git symbolic-ref -q --short HEAD)" = main ] || refuse "not on main"
	[ -z "$(git status --porcelain)" ] || refuse "the checkout is not clean:"$'\n'"$(git status --short)"
}

step() { # say it, and do it unless this is a dry run
	echo "+ $*"
	[ -n "$dry" ] || "$@"
}

number='(0|[1-9][0-9]*)'
[[ $version =~ ^v$number\.$number\.$number$ ]] || refuse "VERSION=${version:-(none)}: want vX.Y.Z, for example v0.2.0"
checkout
if git rev-parse -q --verify "refs/tags/$version" >/dev/null; then refuse "tag $version already exists"; fi
# Asked of origin itself: a tracking ref may be old, and a dry run shouldn't fetch.
remote=$(git ls-remote origin refs/heads/main "refs/tags/$version") || refuse "can't read origin"
if grep -q "refs/tags/$version$" <<<"$remote"; then refuse "tag $version already exists at origin"; fi
head=$(git rev-parse HEAD)
[ "$(awk '$2 == "refs/heads/main" {print $1}' <<<"$remote")" = "$head" ] || refuse "main is not equal to origin/main: pull or push first"
command -v gh >/dev/null || refuse "gh is not installed"
gh auth status >/dev/null 2>&1 || refuse "gh can't sign in to GitHub: see gh auth status"

asset=bin/aw-$(go env GOOS)-$(go env GOARCH)
publish=(gh release create "$version" "$asset" --repo "$(git remote get-url origin)" --verify-tag --title "$version" --generate-notes)

# Without this make's own variables, which would reach the makes that tests run.
step env -u MAKEFLAGS -u MAKELEVEL -u VERSION -u DRY_RUN make test || refuse "make test failed"
if [ -z "$dry" ]; then
	checkout # the tests may have left something, or someone committed meanwhile
	[ "$(git rev-parse HEAD)" = "$head" ] || refuse "main moved while the tests ran"
fi

step git tag -a "$version" -m "aw $version" "$head"
# Until the tag is at origin, a failure takes it back.
[ -n "$dry" ] || trap 'git tag -d "$version" >/dev/null; echo "release: stopped, and the local tag $version is deleted" >&2' EXIT
step make build
if [ -z "$dry" ]; then
	built=$(bin/aw --version)
	[[ $built == "aw $version (commit $head)" ]] || refuse "the build says $built, not $version"
fi
step cp bin/aw "$asset"
step git push origin "refs/tags/$version" || refuse "can't push the tag"
trap - EXIT

if ! step "${publish[@]}"; then
	refuse "tag $version is pushed, but the GitHub release failed. Finish with:"$'\n'"  ${publish[*]}"
fi
[ -z "$dry" ] || echo "Dry run: nothing was changed."
