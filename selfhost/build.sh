#!/bin/sh
# Builds a program of selfhost/ that carries the std/, runtime/ and project templates of this checkout.
#
#   selfhost/build.sh <package> <output> [option of aster build]...
#
# $ASTER is the compiler to build it with (default: aster).
set -eu

if [ $# -lt 2 ]; then
	echo "usage: selfhost/build.sh <package> <output> [option of aster build]..." >&2
	exit 2
fi
package=$1
output=$2
shift 2
case "$output" in /*) ;; *) output=$PWD/$output ;; esac

here=$(cd "$(dirname "$0")" && pwd)
root=$(dirname "$here")
aster=${ASTER:-aster}
case "$aster" in
/*) ;;
*/*) aster=$PWD/$aster ;;
esac

# The program has to be built with the std that it carries, not with the older one of the compiler that builds it.
ASTER_HOME=$root
export ASTER_HOME

cd "$here"
"$aster" run gen_embedded -- "$here/embedded/files.c" "$root" std runtime cmd/aster/templates
"$aster" build "$package" -o "$output" "$@"
