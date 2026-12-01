#!/usr/bin/env bash
# Recompute the coverage baseline table in docs/coverage-baseline.md.
#
#   scripts/coverage.sh                  # table (and header) on stdout
#   scripts/coverage.sh --write          # splice the table into the doc
#   scripts/coverage.sh --packages "./agent ./runtime"
#   scripts/coverage.sh --profile cov.out --no-run   # reuse a profile
#
# The numbers come from `go test -coverprofile`, folded per package, so the
# table and the profile cannot disagree. A failing package is reported in the
# 备注 column and the run still exits 0: this baseline is a measurement, not a
# gate. Pass --strict when a caller does want the test exit code back.
#
# Pure bash 3.2 (macOS /bin/bash) plus go: no jq, no python, no awk.

set -uo pipefail

BEGIN_MARK='<!-- coverage:begin -->'
END_MARK='<!-- coverage:end -->'
# One tab character, computed once: "IFS=$(printf '\t')" inside a read loop
# forks a subshell per line and turns a 2s render into a 2min one.
TAB=$'\t'

doc="docs/coverage-baseline.md"
profile=""
log=""
packages="./..."
timeout="15m"
write=0
run=1
strict=0

usage() {
	cat <<'EOF'
usage: scripts/coverage.sh [options]

  (no option)     print the markdown table to stdout
  --write         splice the table into the doc's coverage markers
  --md PATH       doc to write (default: docs/coverage-baseline.md)
  --packages LIST package patterns for go test (default: ./...)
  --profile PATH  coverage profile path (default: a temp file)
  --log PATH      go test output path (default: a temp file)
  --no-run        reuse --profile/--log instead of running the tests
  --elapsed N     stamp the duration when --no-run is used
  --timeout D     go test timeout (default: 15m)
  --strict        exit with go test's status (default: always 0)
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--write) write=1 ;;
	--md)
		doc="${2:?--md needs a path}"
		shift
		;;
	--profile)
		profile="${2:?--profile needs a path}"
		shift
		;;
	--log)
		log="${2:?--log needs a path}"
		shift
		;;
	--packages)
		packages="${2:?--packages needs a list}"
		shift
		;;
	--timeout)
		timeout="${2:?--timeout needs a duration}"
		shift
		;;
	--no-run) run=0 ;;
	--elapsed)
		# Stamp the duration when re-rendering from a profile produced
		# earlier, so the committed table can still say how long it took.
		elapsed_override="${2:?--elapsed needs seconds}"
		shift
		;;
	--strict) strict=1 ;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "coverage.sh: unknown argument $1" >&2
		usage >&2
		exit 2
		;;
	esac
	shift
done

tmp="$(mktemp -d "${TMPDIR:-/tmp}/harness-coverage.XXXXXX")" || exit 1
trap 'rm -rf "$tmp"' EXIT INT TERM

[ -n "$profile" ] || profile="$tmp/cover.out"
[ -n "$log" ] || log="$tmp/test.log"

module="$(go list -m 2>/dev/null | head -1)"
if [ -z "$module" ]; then
	echo "coverage.sh: not inside a Go module" >&2
	exit 1
fi

test_rc=0
elapsed=0
[ -n "${elapsed_override:-}" ] && elapsed="$elapsed_override"
if [ "$run" -eq 1 ]; then
	echo "coverage.sh: go test $packages -coverprofile=$profile" >&2
	start="$(date +%s)"
	# shellcheck disable=SC2086 # packages is a deliberate word list
	go test -count=1 $packages -coverprofile="$profile" -timeout "$timeout" >"$log" 2>&1
	test_rc=$?
	elapsed=$(( $(date +%s) - start ))
	echo "coverage.sh: go test exited $test_rc after ${elapsed}s" >&2
fi

if [ ! -s "$profile" ]; then
	echo "coverage.sh: no coverage profile at $profile" >&2
	exit 1
fi

# --- fold the profile per package ---------------------------------------
# Profile lines look like
#   github.com/x/y/file.go:12.3,45.6 7 1
# so the last two space-separated fields are the statement count and the hit
# count, and everything before them is "file:range".
: >"$tmp/raw"
# read splits on runs of whitespace, so the three fields come out directly;
# substring surgery on every one of ~20k lines is measurably slower.
while read -r loc stmts count; do
	case "$loc" in
	mode:* | '') continue ;;
	esac
	case "$count" in
	'' | *[!0-9]*) continue ;;
	esac
	case "$stmts" in
	'' | *[!0-9]*) continue ;;
	esac
	file="${loc%:*}"
	pkg="${file%/*}"
	if [ "$count" -gt 0 ]; then
		printf '%s\t%s\t%s\n' "$pkg" "$stmts" "$stmts"
	else
		printf '%s\t%s\t0\n' "$pkg" "$stmts"
	fi
done <"$profile" >"$tmp/raw"

if [ ! -s "$tmp/raw" ]; then
	echo "coverage.sh: the profile has no statements" >&2
	exit 1
fi

sort -t "$TAB" -k1,1 "$tmp/raw" >"$tmp/sorted"

# Bash 3.2 has no associative arrays, so rows are folded in sort order and the
# percentage is kept in tenths of a percent (integer arithmetic only).
: >"$tmp/rows"
prev=""
tot=0
cov=0
emit() { # pkg stmts covered
	if [ -z "$1" ] || [ "${2:-0}" -eq 0 ]; then return; fi
	# Rounded to the nearest tenth so the table reads like go test's own
	# "coverage: 43.7%" line instead of truncating to 43.6%.
	tenths=$(( ($3 * 1000 + $2 / 2) / $2 ))
	printf '%s\t%s\t%s\t%s\n' "$tenths" "$1" "$2" "$3" >>"$tmp/rows"
}
while IFS="$TAB" read -r pkg stmts hits; do
	if [ "$pkg" != "$prev" ]; then
		emit "$prev" "$tot" "$cov"
		prev="$pkg"
		tot=0
		cov=0
	fi
	tot=$(( tot + stmts ))
	cov=$(( cov + hits ))
done <"$tmp/sorted"
emit "$prev" "$tot" "$cov"

if [ ! -s "$tmp/rows" ]; then
	echo "coverage.sh: no packages in the profile" >&2
	exit 1
fi

# --- fold the test log into "package -> status, duration" -----------------
: >"$tmp/status"
if [ -s "$log" ]; then
	while IFS= read -r line || [ -n "$line" ]; do
		status=""
		rest=""
		case "$line" in
		"ok "*)
			status="ok"
			rest="${line#ok}"
			;;
		FAIL*)
			status="FAIL"
			rest="${line#FAIL}"
			;;
		"?"*)
			status="no tests"
			rest="${line#\?}"
			;;
		"	"*)
			# go test -coverprofile lists a package with no test files as
			# "<tab><import path><tab><tab>coverage: 0.0% of statements".
			status="no tests"
			rest="$line"
			;;
		*)
			continue
			;;
		esac
		while :; do
			case "$rest" in
			"	"* | " "*) rest="${rest#?}" ;;
			*) break ;;
			esac
		done
		case "$rest" in
		"$module"*) ;;
		*) continue ;;
		esac
		pkg="${rest%%	*}"
		detail="${rest#"$pkg"}"
		while :; do
			case "$detail" in
			"	"* | " "*) detail="${detail#?}" ;;
			*) break ;;
			esac
		done
		dur="${detail%%	*}"
		# Only "1.2s" / "1m2s" survives; the no-test-file line carries
		# "coverage: 0.0% of statements" in the same field.
		case "$dur" in
		[0-9]*s) ;;
		*) dur="" ;;
		esac
		printf '%s\t%s\t%s\n' "$pkg" "$status" "$dur" >>"$tmp/status"
	done <"$log"
fi

status_of() { # pkg -> "<status><tab><duration>"
	local want="$1" p st dur
	while IFS="$TAB" read -r p st dur; do
		if [ "$p" = "$want" ]; then
			printf '%s\t%s' "$st" "$dur"
			return
		fi
	done <"$tmp/status"
	printf ''
}

# --- render ---------------------------------------------------------------
sort -t "$TAB" -k1,1n -k2,2 "$tmp/rows" >"$tmp/rows_sorted"

# A package can be built and tested yet contribute no statements (a package of
# constants and types only). It still belongs in the table, so it is listed at
# the end with a dash instead of a percentage.
have_pkg() {
	local want="$1" t p s c
	while IFS="$TAB" read -r t p s c; do
		if [ "$p" = "$want" ]; then return 0; fi
	done <"$tmp/rows"
	return 1
}
: >"$tmp/missing"
while IFS="$TAB" read -r p st dur; do
	if have_pkg "$p"; then continue; fi
	printf '%s\t%s\t%s\n' "$p" "$st" "$dur" >>"$tmp/missing"
done <"$tmp/status"
if [ -s "$tmp/missing" ]; then
	sort -t "$TAB" -k1,1 "$tmp/missing" >"$tmp/missing_sorted"
fi

gv="$(go env GOVERSION 2>/dev/null)"
[ -n "$gv" ] || gv="go (unknown)"
cmd_shown="go test -count=1 $packages -coverprofile=cover.out"

{
	echo "$BEGIN_MARK"
	echo
	echo '### 覆盖率表（`scripts/coverage.sh` 生成，勿手改本块）'
	echo
	echo '| 项 | 值 |'
	echo '|---|---|'
	echo "| 采集命令 | \`$cmd_shown\` |"
	echo "| go 版本 | \`$gv\` |"
	echo "| 采集日期（UTC） | $(date -u +%Y-%m-%d) |"
	if [ "$elapsed" -gt 0 ]; then
		echo "| 耗时 | ${elapsed}s |"
	else
		echo '| 耗时 | —（`--no-run`，复用已有 profile） |'
	fi
	echo
	echo '| 包 | 覆盖率 | 备注 |'
	echo '|---|---:|---|'
	total_stmts=0
	total_cov=0
	while IFS="$TAB" read -r tenths pkg stmts hits; do
		total_stmts=$(( total_stmts + stmts ))
		total_cov=$(( total_cov + hits ))
		short="${pkg#"$module"/}"
		if [ "$short" = "$pkg" ]; then short="(root)"; fi
		pct="$(printf '%d.%d%%' $(( tenths / 10 )) $(( tenths % 10 )))"
		info="$(status_of "$pkg")"
		st="${info%%	*}"
		dur="${info#*	}"
		case "$st" in
		ok) note="ok" ;;
		FAIL) note="**FAIL**" ;;
		'no tests') note="无测试文件" ;;
		'') note="（本次未跑）" ;;
		*) note="$st" ;;
		esac
		if [ -n "$dur" ]; then note="$note $dur"; fi
		printf '| `%s` | %s | %s |\n' "$short" "$pct" "$note"
	done <"$tmp/rows_sorted"
	if [ -s "${tmp}/missing_sorted" ]; then
		while IFS="$TAB" read -r pkg st dur; do
			short="${pkg#"$module"/}"
			if [ "$short" = "$pkg" ]; then short="(root)"; fi
			note="无 statements"
			if [ -n "$dur" ]; then note="$note · $dur"; fi
			printf '| `%s` | — | %s |\n' "$short" "$note"
		done <"$tmp/missing_sorted"
	fi
	if [ "$total_stmts" -gt 0 ]; then
		tenths=$(( total_cov * 1000 / total_stmts ))
		printf '| **合计** | **%d.%d%%** | %d/%d statements |\n' \
			$(( tenths / 10 )) $(( tenths % 10 )) "$total_cov" "$total_stmts"
	fi
	echo
	echo "$END_MARK"
} >"$tmp/block"

# --- output ---------------------------------------------------------------
if [ "$write" -eq 1 ]; then
	if [ -f "$doc" ] && grep -qxF "$BEGIN_MARK" "$doc"; then
		skip=0
		while IFS= read -r line || [ -n "$line" ]; do
			if [ "$line" = "$BEGIN_MARK" ]; then
				cat "$tmp/block"
				skip=1
				continue
			fi
			if [ "$line" = "$END_MARK" ]; then
				skip=0
				continue
			fi
			if [ "$skip" -eq 0 ]; then printf '%s\n' "$line"; fi
		done <"$doc" >"$tmp/doc.new"
		cat "$tmp/doc.new" >"$doc"
		echo "coverage.sh: updated the table in $doc" >&2
	else
		{
			echo '# 覆盖率基线'
			echo
			echo '> 本表由 `scripts/coverage.sh --write` 生成：标记块之外的手写部分不会被覆盖。'
			echo
			cat "$tmp/block"
		} >"$doc"
		echo "coverage.sh: wrote $doc" >&2
	fi
else
	cat "$tmp/block"
fi

failures="$(grep -c '	FAIL	' "$tmp/status" 2>/dev/null || true)"
if [ "${failures:-0}" -gt 0 ]; then
	echo "coverage.sh: $failures package(s) failed; see $log" >&2
fi
if [ "$strict" -eq 1 ]; then
	exit "$test_rc"
fi
exit 0
