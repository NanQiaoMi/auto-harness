#!/usr/bin/env bash
# checklinks.sh - offline checker for relative Markdown links.
#
# Scope: README.md and docs/**/*.md (recursive). For every [text](target) the
# script verifies that a *relative* target exists on disk, resolved against
# the directory of the file that contains the link.
#
# Verified:   relative paths, files and directories (trailing slash), the path
#             part of "foo.md#anchor" and "foo.md?query", targets written as
#             <angle brackets>, and a trailing link title ("foo.md" "title").
# Ignored:    http(s):// and any other scheme (mailto:, tel:, data:, C:),
#             protocol-relative "//host/path", plain "#anchor", absolute
#             filesystem paths ("/etc/hosts"), empty targets.
# Skipped:    everything inside ``` / ~~~ fenced code blocks and inside inline
#             `code spans`, so fake links in examples do not report.
# Anchors:    not verified. "foo.md#section" only requires foo.md to exist.
#
# Known blind spots (deliberate, listed so the report is honest):
#   - a link whose text holds an image, [![alt](img.png)](page.md): only
#     img.png is checked, page.md is not;
#   - reference style "[text][ref]" links and HTML <a href="...">;
#   - a link folded across two source lines;
#   - on a case-insensitive filesystem (default macOS) "Memory.md" matches
#     "memory.md"; Linux CI catches it, this machine does not;
#   - unescaped parentheses inside a target: "foo(1).md" is cut at "foo(1".
#
# Output:  one line per broken link, "file:line: target"; a summary on stderr.
# Exit:    0 all links resolve, 1 at least one broken link, 2 setup problem.
#
# Zero dependencies beyond bash: parsing uses bash pattern matching, so the
# script behaves the same on macOS (bash 3.2) and Linux (bash 5). Only find
# and sort are shelled out for file discovery, with a portable invocation.
#
# Usage:
#   bash scripts/checklinks.sh
set -u

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
root=$(cd -- "$script_dir/.." && pwd)
cd -- "$root" || { echo "checklinks: cannot enter $root" >&2; exit 2; }

files=()
[ -f README.md ] && files+=("README.md")
collect_docs() {
  # Prefer NUL-separated output so paths with spaces survive; BSD sort and
  # GNU sort disagree about -z, so probe it once instead of assuming.
  if printf '' | sort -z >/dev/null 2>&1; then
    while IFS= read -r -d '' f; do
      files+=("$f")
    done < <(find docs -type f -name '*.md' -print0 2>/dev/null | LC_ALL=C sort -z)
  else
    while IFS= read -r f; do
      files+=("$f")
    done < <(find docs -type f -name '*.md' 2>/dev/null | LC_ALL=C sort)
  fi
}

[ -d docs ] && collect_docs

if [ "${#files[@]}" -eq 0 ]; then
  echo "checklinks: no Markdown files found (run from the repository root)" >&2
  exit 2
fi

# Regexes live in variables: bash cannot parse "[[ ... =~ ...( ... ) ]]"
# with the parentheses written inline.
link_re='\[[^]]*\]\(([^)]*)\)'
title_re="^([^[:space:]]+)[[:space:]]+[\"'(]"
bt='`'

# Drop inline `code spans`. A documented example such as `[x](y)` is
# documentation, not a link. An unmatched backtick means the span never
# closes, so the rest of the line is kept as written.
strip_inline_code() {
  local work out before rest
  work=$1
  out=
  while [[ $work == *"$bt"* ]]; do
    before=${work%%"$bt"*}
    rest=${work#*"$bt"}
    if [[ $rest == *"$bt"* ]]; then
      out=$out$before
      work=${rest#*"$bt"}
    else
      work=$before$bt$rest
      break
    fi
  done
  printf '%s' "$out$work"
}

broken=0
checked=0
scanned=0

for file in "${files[@]}"; do
  scanned=$((scanned + 1))
  dir=$(dirname -- "$file")
  lineno=0
  in_fence=0
  while IFS= read -r line || [ -n "$line" ]; do
    lineno=$((lineno + 1))
    line=${line%$'\r'}

    # Fence tracking: a line whose first non-space characters are ``` or ~~~
    # opens or closes a code block. Everything inside is example text.
    # The trim only runs for indented lines: stripping leading blanks on
    # every line is the slowest thing a bash loop can do at this size.
    case $line in
      [![:space:]]*) trimmed=$line ;;
      *) trimmed=${line#"${line%%[![:space:]]*}"} ;;
    esac
    case $trimmed in
      '```'* | '~~~'*)
        if [ "$in_fence" -eq 0 ]; then in_fence=1; else in_fence=0; fi
        continue
        ;;
    esac
    if [ "$in_fence" -eq 1 ]; then continue; fi

    # Most lines carry no link at all; skipping them here is much cheaper
    # than entering the extraction loop below.
    case $line in
      *']('*) ;;
      *) continue ;;
    esac

    # Only pay for a subshell when the line also has a backtick.
    work=$line
    case $line in
      *"$bt"*) work=$(strip_inline_code "$line") ;;
    esac
    case $work in
      *']('*) ;;
      *) continue ;;
    esac

    # Collect every [text](target) on the line. Image links ![alt](src) are
    # caught by the same pattern, which is what we want for local images.
    rest=$work
    while [[ $rest == *']('* ]] && [[ $rest =~ $link_re ]]; do
      match=${BASH_REMATCH[0]}
      target=${BASH_REMATCH[1]}
      rest=${rest#*"$match"}

      # Trim surrounding blanks.
      target=${target#"${target%%[![:space:]]*}"}
      target=${target%"${target##*[![:space:]]}"}
      [ -z "$target" ] && continue

      # "foo.md "title"" / "foo.md 'title'" -> drop the title.
      if [[ $target =~ $title_re ]]; then
        target=${BASH_REMATCH[1]}
      fi
      # <foo bar.md> -> foo bar.md
      case $target in
        '<'*'>') target=${target#<}; target=${target%>} ;;
      esac
      # Minimal percent-decoding for the one case that shows up in practice.
      target=${target//%20/ }

      # Skip everything that is not a relative path.
      case $target in
        '#'* | '/'* | '//'* ) continue ;;
      esac
      if [[ $target =~ ^[a-zA-Z][a-zA-Z0-9+.-]*: ]]; then continue; fi

      # Only the path part is verified; anchors and queries are not.
      path=${target%%#*}
      path=${path%%\?*}
      [ -z "$path" ] && continue

      checked=$((checked + 1))
      if [ ! -e "$dir/$path" ]; then
        printf '%s:%s: %s\n' "$file" "$lineno" "$target"
        broken=$((broken + 1))
      fi
    done
  done < "$file"
done

if [ "$broken" -gt 0 ]; then
  printf 'checklinks: %d broken link(s), %d checked in %d file(s)\n' \
    "$broken" "$checked" "$scanned" >&2
  exit 1
fi

printf 'checklinks: ok, %d link(s) checked in %d file(s)\n' "$checked" "$scanned" >&2
exit 0
