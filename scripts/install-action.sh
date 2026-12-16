#!/usr/bin/env bash
# Installs tautan for the GitHub Action (action.yml).
#
# For a release tag such as v0.1.0 it downloads the matching binary from the GitHub release and
# checks it against the release's checksums.txt. If there is no release for the version, or no
# binary for this runner, it prints "source=..." to $GITHUB_OUTPUT so the action builds tautan
# with Go instead.
#
# Environment:
#   VERSION      the version to install: a tag like v0.1.0, "latest", or empty for the action's
#                own ref
#   ACTION_REF   the ref the action was used at, as in "uses: ryanputraa/tautan@v0.1.0"; when
#                empty, the last part of GITHUB_ACTION_PATH, where the runner put that ref
#   ACTION_REPO  the action's repository, like ryanputraa/tautan
set -euo pipefail

if [[ -z "${ACTION_REF:-}" && -n "${GITHUB_ACTION_PATH:-}" ]]; then
	ACTION_REF="$(basename "$GITHUB_ACTION_PATH")"
fi

version="${VERSION:-}"
source="action" # build from the action's own files, which are the code at its ref
if [[ -n "$version" ]]; then
	source="module" # go install the requested version
else
	version="${ACTION_REF:-}"
fi

out="${GITHUB_OUTPUT:-/dev/null}"
fallback() {
	echo "$1; building tautan from source instead." >&2
	echo "source=$source" >>"$out"
	echo "version=$version" >>"$out"
	if ! command -v go >/dev/null; then
		echo "need-go=true" >>"$out"
	fi
	exit 0
}

if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
	fallback "No release binary for ref '${version:-none}'"
fi

case "${RUNNER_OS:-$(uname -s)}" in
Linux) os=linux ;;
macOS | Darwin) os=darwin ;;
Windows | MINGW* | MSYS*) os=windows ;;
*) fallback "No release binary for this operating system" ;;
esac
case "${RUNNER_ARCH:-$(uname -m)}" in
X64 | x86_64 | amd64) arch=amd64 ;;
ARM64 | arm64 | aarch64) arch=arm64 ;;
*) fallback "No release binary for this CPU" ;;
esac
ext=""
if [[ "$os" == windows ]]; then
	ext=".exe"
fi

asset="tautan_${os}_${arch}${ext}"
base="${GITHUB_SERVER_URL:-https://github.com}/${ACTION_REPO:-ryanputraa/tautan}/releases/download/${version}"
dir="${RUNNER_TEMP:-${TMPDIR:-/tmp}}/tautan-${version}"
mkdir -p "$dir"

if ! curl -fsSL --retry 3 -o "$dir/checksums.txt" "$base/checksums.txt" ||
	! curl -fsSL --retry 3 -o "$dir/tautan${ext}" "$base/$asset"; then
	fallback "Could not download $asset for $version"
fi

want="$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$dir/checksums.txt")"
if command -v sha256sum >/dev/null; then
	got="$(sha256sum "$dir/tautan${ext}" | awk '{ print $1 }')"
else
	got="$(shasum -a 256 "$dir/tautan${ext}" | awk '{ print $1 }')"
fi
if [[ -z "$want" || "$want" != "$got" ]]; then
	echo "The checksum of $asset does not match checksums.txt." >&2
	exit 1
fi

chmod +x "$dir/tautan${ext}"
echo "$dir" >>"${GITHUB_PATH:-/dev/null}"
echo "source=release" >>"$out"
echo "version=$version" >>"$out"
echo "Installed tautan $version from the release." >&2
