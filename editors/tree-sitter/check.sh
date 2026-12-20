#!/bin/sh
# Check the Tree-sitter grammar against the Aster sources in this repository.
#
#   1. tree-sitter generate (writes src/, which git ignores)
#   2. parse every tracked .aster file; fail on any ERROR or MISSING node
#   3. run queries/highlights.scm over the same files; fail if the query
#      names a node, field or token that the grammar does not have
#
# Needs tree-sitter-cli on PATH (the version pinned in package.json) and a
# C compiler, which tree-sitter uses to build the parser. Runs from any
# directory; CI runs it as the "Tree-sitter grammar" job.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(git -C "$here" rev-parse --show-toplevel)
cd "$here"

pinned=$(sed -n 's/.*"tree-sitter-cli": *"\([^"]*\)".*/\1/p' package.json)
if ! command -v tree-sitter >/dev/null 2>&1; then
	echo "error: tree-sitter not found; install it with: npm install -g tree-sitter-cli@$pinned" >&2
	exit 1
fi
have=$(tree-sitter --version | awk '{print $2}')
if [ "$have" != "$pinned" ]; then
	echo "warning: tree-sitter-cli is $have, package.json pins $pinned" >&2
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# An empty parser directory keeps tree-sitter from warning that none is
# configured; it still loads the grammar in the current directory.
mkdir "$tmp/grammars"
printf '{"parser-directories": ["%s"]}\n' "$tmp/grammars" >"$tmp/config.json"

git -C "$root" ls-files '*.aster' | awk -v r="$root" '{print r "/" $0}' >"$tmp/paths"
count=$(wc -l <"$tmp/paths" | tr -d ' ')
if [ "$count" -eq 0 ]; then
	echo "error: no tracked .aster files found" >&2
	exit 1
fi

echo "== tree-sitter generate"
tree-sitter generate

echo "== tree-sitter parse ($count files)"
status=0
tree-sitter parse --quiet --rebuild --config-path "$tmp/config.json" \
	--paths "$tmp/paths" >"$tmp/parse" 2>&1 || status=$?
# With --quiet, tree-sitter prints one line per file that has an error:
# path, timings, then the first ERROR or MISSING node with its 0-based
# [row, column]. Print those as path:line:column, 1-based. Older and newer
# CLIs differ in exit status, so also look for the nodes themselves.
if [ "$status" -ne 0 ] || grep -q -e '(ERROR' -e '(MISSING' "$tmp/parse"; then
	awk -F '\t' -v r="$root/" '
		match($0, /\((ERROR|MISSING)[^[]*\[[0-9]+, [0-9]+\]/) {
			node = substr($0, RSTART + 1, RLENGTH - 1)
			pos = substr(node, index(node, "[") + 1)
			sub(/\]$/, "", pos)
			split(pos, rc, ", ")
			sub(/ *\[.*/, "", node)
			path = $1
			sub(/ +$/, "", path)
			if (index(path, r) == 1) path = substr(path, length(r) + 1)
			printf "%s:%d:%d: syntax error (%s)\n", path, rc[1] + 1, rc[2] + 1, node
		}' "$tmp/parse" >"$tmp/errors"
	# Fall back to the raw output if its format was not recognised.
	if [ -s "$tmp/errors" ]; then
		cat "$tmp/errors" >&2
	else
		cat "$tmp/parse" >&2
	fi
	echo "error: the grammar does not parse every tracked .aster file (parse exited $status)" >&2
	exit 1
fi
echo "ok: all $count files parse without errors"

echo "== tree-sitter query queries/highlights.scm"
if ! tree-sitter query --quiet --config-path "$tmp/config.json" \
	queries/highlights.scm --paths "$tmp/paths" >/dev/null; then
	echo "error: queries/highlights.scm does not match the grammar" >&2
	exit 1
fi
echo "ok: highlights.scm is valid for the grammar"
