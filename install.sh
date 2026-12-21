#!/bin/sh
# Installs the aster toolchain from a GitHub release.
#
#   curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh
#   curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh -s v0.0.5    # a given release
#
# The binary goes in $ASTER_HOME/bin (default: ~/.aster/bin). ASTER_HOME is the toolchain's home, the same variable the
# compiler reads to find std/ and runtime/; an installed binary carries those inside, so it runs without ASTER_HOME set.
#
# The download is checked against the release's SHA256SUMS. Every release file also carries a signed build provenance
# attestation; to check that a file was built from this repository by its release workflow, run (needs the gh CLI):
#
#   gh attestation verify aster-<os>-<arch>.tar.gz --repo dspaccapeli/aster
#
# Everything runs inside main, called on the last line, so a download cut short runs nothing.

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

	tmp="$(mktemp -d 2>/dev/null || mktemp -d -t aster)"
	staged=""
	trap 'rm -rf "$tmp"; [ -z "$staged" ] || rm -f "$staged"' EXIT
	trap 'exit 1' HUP INT TERM

	say "downloading $asset (${version:-latest release})"
	download "$base/$asset" "$tmp/$asset"
	download "$base/SHA256SUMS" "$tmp/SHA256SUMS"

	want="$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
	[ -n "$want" ] || die "SHA256SUMS has no entry for $asset"
	got="$(sha256 "$tmp/$asset")"
	[ "$want" = "$got" ] || die "checksum mismatch for $asset: expected $want, got $got"

	mkdir -p "$tmp/x"
	tar -xzf "$tmp/$asset" -C "$tmp/x"
	[ -f "$tmp/x/aster" ] || die "$asset does not contain the aster binary"

	mkdir -p "$bin" || die "cannot create install directory $bin"
	[ ! -d "$bin/aster" ] || die "$bin/aster is a directory"
	# Stage and test the new binary beside the old one before replacing it.
	staged="$(mktemp "$bin/.aster.XXXXXX")" || die "cannot write to $bin"
	cp "$tmp/x/aster" "$staged"
	chmod 755 "$staged"
	installed_version="$("$staged" --version)" || die "the downloaded aster binary could not run"
	mv -f "$staged" "$bin/aster"
	for license in LICENSE-APACHE LICENSE-MIT; do
		if [ -f "$tmp/x/$license" ]; then cp "$tmp/x/$license" "$root/$license"; fi
	done

	say "installed $installed_version to $bin/aster"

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
		curl --proto '=https' --tlsv1.2 -fsSL "$1" -o "$2" || die "could not download $1"
	elif have wget; then
		# BusyBox wget (Alpine) has no --https-only. The URLs are https either way; the flag refuses http redirects.
		if wget --help 2>&1 | grep -q -- --https-only; then
			wget -q --https-only -O "$2" "$1" || die "could not download $1"
		else
			wget -q -O "$2" "$1" || die "could not download $1"
		fi
	else
		die "neither curl nor wget was found; install one and try again"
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

main "$@"
