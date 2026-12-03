#!/usr/bin/env bash
# Cross-compile the harness CLI for every supported platform and write
# sha256 checksums next to the binaries.
#
#   scripts/release.sh                 # version from git describe --tags --always --dirty
#   scripts/release.sh <version>       # explicit version
#   VERSION=<version> scripts/release.sh  # explicit version via the environment
#
# The version is injected with
#
#   -ldflags "-X github.com/NanQiaoMi/auto-harness/version.Version=<version>"
#
# so `harness -version`, the LLM User-Agent, telemetry and both MCP sides
# report exactly the version passed in here.
#
# Only bash and go are required; no external tool beyond the checksum helper
# that every host already has (sha256sum, or shasum on macOS).
set -euo pipefail

# Never depend on the caller's directory: everything is relative to the repo.
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

# A positional argument wins over VERSION; both fall back to git describe.
version="${1:-${VERSION:-}}"
if [ -z "$version" ]; then
	if ! version="$(git describe --tags --always --dirty 2>/dev/null)"; then
		echo 'release: no version given and git describe failed; pass one explicitly' >&2
		exit 1
	fi
fi

# Version strings may contain "/" (branch-derived tags); file names may not.
safe_version="$(printf '%s' "$version" | tr '/ ' '__')"

# GOOS/GOARCH pairs. Windows binaries carry the .exe suffix.
targets=(
	'darwin amd64'
	'darwin arm64'
	'linux amd64'
	'linux arm64'
	'windows amd64'
	'windows arm64'
)

dist='dist'
# Start from an empty directory: stale binaries must never end up in the
# checksum file or in a CI artifact.
rm -rf "$dist"
mkdir -p "$dist"

echo "building auto-harness ${version}"
for target in "${targets[@]}"; do
	read -r goos goarch <<<"$target"
	name="harness-${goos}-${goarch}"
	if [ "$goos" = 'windows' ]; then
		name="${name}.exe"
	fi
	echo "  ${name}"
	# CGO off keeps the binaries static and cross-compilable without a
	# target toolchain; -trimpath keeps build paths out of the binary.
	CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
		go build -trimpath \
		-ldflags "-s -w -X github.com/NanQiaoMi/auto-harness/version.Version=${version}" \
		-o "${dist}/${name}" ./cmd/harness
done

# sha256sum is the GNU name, shasum the one macOS ships. Both emit the
# "<hash>  <file>" format that `sha256sum -c` and `shasum -a 256 -c` read.
if command -v sha256sum >/dev/null 2>&1; then
	hasher=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
	hasher=(shasum -a 256)
else
	echo 'release: neither sha256sum nor shasum is on PATH' >&2
	exit 1
fi

checksums="harness-${safe_version}.sha256"
# Checksum only the binaries: the checksum file names itself, and a second
# run must not fold the previous file into the new one.
binaries=()
for file in "${dist}"/harness-*; do
	case "$file" in
	*.sha256) continue ;;
	esac
	binaries+=("$(basename "$file")")
done
(
	cd "$dist"
	"${hasher[@]}" "${binaries[@]}" >"$checksums"
)

echo
echo "artifacts in ${dist}/"
for file in "${dist}"/harness-*; do
	case "$file" in
	*.sha256) continue ;;
	esac
	size="$(wc -c <"$file" | tr -d ' ')"
	printf '  %-30s %12s bytes\n' "$(basename "$file")" "$size"
done

echo
echo "checksums: ${dist}/${checksums}"
cat "${dist}/${checksums}"
