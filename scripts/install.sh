#!/bin/sh
# Installs the goomba command:
#
#   curl -fsSL https://github.com/richinsley/goomba/releases/latest/download/install.sh | sh
#
# It downloads one archive from the same GitHub release, checks it against the
# sha256 written below when the release was built, and puts the program in
# ~/.local/bin. It needs no root, and changes nothing else.
#
#   GOOMBA_INSTALL_DIR   where to put the program instead
#   GOOMBA_DOWNLOAD_URL  where to find the archives instead (a mirror); they
#                        must have the same sha256
#
# In the repository this file is a template: scripts/build-release.sh fills in
# the version and the digests.
set -eu

version='@VERSION@'
sums='@SHA256SUMS@'

fail() {
	echo "goomba install: $*" >&2
	exit 1
}

have() { command -v "$1" >/dev/null 2>&1; }

platform() {
	os=$(uname -s)
	arch=$(uname -m)
	# A shell running under Rosetta says x86_64 on Apple Silicon.
	if [ "$os" = Darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		arch=arm64
	fi
	case "$os-$arch" in
	Linux-x86_64 | Linux-amd64) echo linux-64 ;;
	Linux-aarch64 | Linux-arm64) echo linux-aarch64 ;;
	Darwin-arm64) echo osx-arm64 ;;
	Darwin-x86_64) echo osx-64 ;;
	*) fail "there is no release for $os on $arch" ;;
	esac
}

download() { # URL FILE
	if have curl; then
		curl --proto '=https,file' --proto-redir '=https' -fsSL --retry 3 -o "$2" "$1"
	elif have wget; then
		wget -q -O "$2" "$1"
	else
		fail "curl or wget is needed"
	fi
}

sha256() { # FILE
	if have sha256sum; then
		sha256sum "$1"
	elif have shasum; then
		shasum -a 256 "$1"
	else
		fail "sha256sum or shasum is needed"
	fi | cut -d ' ' -f 1
}

main() {
	case "$version" in
	v[0-9]*) ;;
	*) fail "this is the template from the source tree; use the install.sh of a release" ;;
	esac
	if [ -n "${GOOMBA_INSTALL_DIR:-}" ]; then
		dir=$GOOMBA_INSTALL_DIR
	else
		[ -n "${HOME:-}" ] || fail "HOME is not set; set GOOMBA_INSTALL_DIR"
		dir=$HOME/.local/bin
	fi
	case "$dir" in
	/*) ;;
	*) fail "GOOMBA_INSTALL_DIR must be an absolute path" ;;
	esac

	plat=$(platform)
	file=goomba-$version-$plat.tar.gz
	want=$(printf '%s\n' "$sums" | awk -v f="$file" '$2 == f { print $1 }')
	[ "${#want}" -eq 64 ] || fail "this release has no $file"

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM
	echo "downloading goomba $version for $plat"
	download "${GOOMBA_DOWNLOAD_URL:-https://github.com/richinsley/goomba/releases/download/$version}/$file" "$tmp/$file" ||
		fail "cannot download $file"
	got=$(sha256 "$tmp/$file")
	[ "$got" = "$want" ] || fail "$file has sha256 $got, not $want; nothing was installed"
	tar -xzf "$tmp/$file" -C "$tmp"
	"$tmp/goomba/goomba" version >/dev/null || fail "the program does not run on this machine; nothing was installed"

	mkdir -p "$dir"
	# Copied beside the old program, then renamed over it in one step.
	new=$dir/.goomba-install-$$
	trap 'rm -rf "$tmp" "$new"' EXIT
	cp "$tmp/goomba/goomba" "$new"
	chmod 755 "$new"
	mv -f "$new" "$dir/goomba"
	echo "installed $dir/goomba"

	run=goomba
	case ":${PATH:-}:" in
	*":$dir:"*)
		found=$(command -v goomba || true)
		[ "$found" = "$dir/goomba" ] || echo "note: goomba on your PATH is $found, not this one"
		;;
	*)
		run=$dir/goomba
		echo
		echo "$dir is not on your PATH. Add this to your shell's startup file:"
		echo "  export PATH=\"$dir:\$PATH\""
		;;
	esac
	echo
	echo "Try it:"
	echo "  $run create -n demo python=3.12 pip"
	echo "  $run run -n demo python"
	echo
	echo "For \"goomba activate demo\", add this to your shell's startup file:"
	echo "  eval \"\$($run shell-hook)\""
}

# Called last, so that a download cut short runs nothing.
main
