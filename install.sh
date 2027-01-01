#!/bin/sh
# Installs the aster toolchain from a GitHub release.
#
#   curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh
#   curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh -s v0.0.5    # a given release
#
# Each version goes in a folder of its own, $ASTER_HOME/versions/<version> (default: ~/.aster/versions/<version>), with the
# standard library that belongs to it. $ASTER_HOME/bin/aster is a symbolic link to the one in use.
#
# The download is checked against the release's SHA256SUMS. Every release file also carries a signed build provenance
# attestation; to check that a file was built from this repository by its release workflow, run (needs the gh CLI):
#
#   gh attestation verify aster-<os>-<arch>.tar.gz --repo dspaccapeli/aster
#
# Requires curl or GNU Wget with TLS certificate verification.
# Everything runs inside main, called in a complete group on the last line, so a download cut short runs nothing.

main() {
	set -eu
	repo="dspaccapeli/aster"

	version=""
	case $# in
	0) ;;
	1)
		case "$1" in
		-h | --help)
			echo "usage: install.sh [version]    (such as v0.0.5; default: the latest release)"
			exit 0
			;;
		-*) die "unknown option $1; usage: install.sh [version]" ;;
		*) version="$1" ;;
		esac
		;;
	*) die "too many arguments; usage: install.sh [version]" ;;
	esac

	case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) die "there is no aster build for $(uname -s); builds exist for macOS and Linux" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "there is no aster build for $(uname -m) CPUs; builds exist for x86_64 (amd64) and arm64" ;;
	esac
	# A Rosetta shell on Apple silicon reports x86_64: install the native build instead.
	if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		arch=arm64
	fi

	asset="aster-$os-$arch.tar.gz"
	if [ -n "$version" ]; then
		case "$version" in v*) ;; *) version="v$version" ;; esac
		base="https://github.com/$repo/releases/download/$version"
	else
		base="https://github.com/$repo/releases/latest/download"
	fi
	if [ -n "${ASTER_HOME:-}" ]; then
		root="$ASTER_HOME"
	elif [ -n "${HOME:-}" ]; then
		root="$HOME/.aster"
	else
		die "neither HOME nor ASTER_HOME is set, so there is nowhere to install; set ASTER_HOME to the install folder"
	fi
	bin="$root/bin"
	versions="$root/versions"

	tmp="$(mktemp -d 2>/dev/null || mktemp -d -t aster)"
	staged=""
	trap 'rm -rf "$tmp"; [ -z "$staged" ] || rm -rf "$staged"' EXIT
	trap 'exit 1' HUP INT TERM

	say "downloading $asset (${version:-latest release})"
	download "$base/$asset" "$tmp/$asset"
	download "$base/SHA256SUMS" "$tmp/SHA256SUMS"

	want="$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
	[ -n "$want" ] || die "SHA256SUMS has no entry for $asset"
	got="$(sha256 "$tmp/$asset")"
	[ "$want" = "$got" ] || die "checksum mismatch for $asset: expected $want, got $got"

	mkdir -p "$bin" "$versions" || die "cannot create $bin and $versions"
	[ ! -d "$bin/aster" ] || die "$bin/aster is a directory"
	# Unpack and test the new version beside the old one before switching to it.
	staged="$(mktemp -d "$versions/.new.XXXXXX")" || die "cannot write to $versions"
	mkdir "$staged/new"
	tar -xzf "$tmp/$asset" -C "$staged/new"
	# Up to v0.0.11, a release is a single binary that holds its standard library.
	if [ -f "$staged/new/aster" ]; then
		mkdir "$staged/new/bin"
		mv "$staged/new/aster" "$staged/new/bin/aster"
	fi
	[ -f "$staged/new/bin/aster" ] || die "$asset does not contain the aster binary"
	installed_version="$("$staged/new/bin/aster" --version)" || die "the downloaded aster binary could not run"
	name="${installed_version#aster }"
	case "$name" in
	v*[!A-Za-z0-9.+-]* | [!v]* | "") die "the downloaded aster binary has an unexpected version: $installed_version" ;;
	esac

	previous="$(readlink "$bin/aster" 2>/dev/null || true)"
	if [ -e "$versions/$name" ]; then mv "$versions/$name" "$staged/old"; fi
	if ! mv "$staged/new" "$versions/$name"; then
		[ ! -e "$staged/old" ] || mv "$staged/old" "$versions/$name"
		die "cannot write to $versions/$name"
	fi
	# A rename replaces the link at once, so there is an aster at every moment.
	ln -s "../versions/$name/bin/aster" "$staged/link"
	mv -f "$staged/link" "$bin/aster"

	# Keep the version that was in use, since an editor may still run its language server. Delete those before it.
	if [ "$previous" != "../versions/$name/bin/aster" ]; then
		for old in "$versions"/v*; do
			case "$previous" in "../versions/${old##*/}/bin/aster") continue ;; esac
			if [ "$old" != "$versions/$name" ] && [ -f "$old/bin/aster" ]; then rm -rf "$old"; fi
		done
	fi

	say "installed $installed_version to $versions/$name, and linked $bin/aster to it"

	if have clang; then
		:
	elif have gcc; then
		warn "clang was not found but gcc was. aster uses clang by default; to use gcc, add this to your shell profile:"
		echo "    export CC=gcc"
	else
		if [ "$os" = darwin ]; then
			hint="install the Command Line Tools with: xcode-select --install"
		else
			hint="install clang or gcc with your package manager"
		fi
		warn "neither clang nor gcc was found; aster needs a C compiler to build programs: $hint"
	fi

	case ":${PATH}:" in
	*":$bin:"*) ;;
	*)
		echo
		echo "To put aster on your PATH, add this line to your shell profile (~/.zshrc, ~/.bashrc, ...):"
		echo
		echo "    export PATH=\"$bin:\$PATH\""
		;;
	esac
	echo
	echo "Get started:"
	echo
	echo "    aster init hello && cd hello"
	echo "    aster run"
}

say() { echo "aster-install: $*"; }
warn() { echo "aster-install: warning: $*" >&2; }
die() {
	echo "aster-install: error: $*" >&2
	exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

download() {
	if have curl; then
		curl --no-insecure --proto '=https' --tlsv1.2 -fsSL "$1" -o "$2" || die "could not download $1"
	elif have wget && wget --version 2>/dev/null | grep -q '^GNU Wget '; then
		wget -q --https-only --check-certificate=on -O "$2" "$1" || die "could not download $1"
	else
		die "install curl or GNU Wget to download over verified HTTPS; BusyBox wget may lack certificate verification"
	fi
}

sha256() {
	if have sha256sum; then
		sha256sum "$1" | awk '{ print $1 }'
	elif have shasum; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	elif have openssl; then
		openssl dgst -sha256 "$1" | awk '{ print $NF }'
	else
		die "no SHA-256 tool found (sha256sum, shasum or openssl), so the download cannot be verified"
	fi
}

{ main "$@"; }
