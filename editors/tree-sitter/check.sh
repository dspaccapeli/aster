#!/bin/sh
# Check the Tree-sitter grammar against the Aster sources in this repository.
#
#   1. tree-sitter generate (writes src/, where git ignores all but scanner.c)
#   2. compare the trees of the cases in test/corpus/ with those written there
#   3. parse every tracked .aster file; fail on any ERROR or MISSING node
#   4. run queries/highlights.scm over the same files; fail if the query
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

echo "== tree-sitter test"
tree-sitter test --rebuild --config-path "$tmp/config.json"

echo "== tree-sitter parse ($count files)"
tree-sitter parse --quiet --rebuild --config-path "$tmp/config.json" \
	--paths "$tmp/paths"
echo "ok: all $count files parse without errors"

echo "== tree-sitter query queries/highlights.scm"
tree-sitter query --quiet --config-path "$tmp/config.json" \
	queries/highlights.scm --paths "$tmp/paths" >/dev/null
echo "ok: highlights.scm is valid for the grammar"
