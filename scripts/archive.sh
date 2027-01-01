#!/bin/sh
# Packs an aster binary with the files that it needs beside it into the archive of a release.
#
#   scripts/archive.sh <binary> <output.tar.gz>
#
# The archive holds what install.sh puts in versions/<version>/: bin/aster, std/, runtime/, templates/ and the licenses.
set -eu

if [ $# -ne 2 ]; then
	echo "usage: scripts/archive.sh <binary> <output.tar.gz>" >&2
	exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

mkdir "$stage/bin"
cp "$1" "$stage/bin/aster"
chmod 755 "$stage/bin/aster"
for file in std runtime templates LICENSE-APACHE LICENSE-MIT; do
	cp -R "$root/$file" "$stage/$file"
done
tar -czf "$2" -C "$stage" bin std runtime templates LICENSE-APACHE LICENSE-MIT
