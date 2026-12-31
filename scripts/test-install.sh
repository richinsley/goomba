#!/bin/sh
# test-install.sh DIR runs the install.sh that build-release.sh put in DIR, with
# DIR as the download site: it must install the program for this machine, and
# must install nothing when the archive is not the one it was made with.
set -eu
dist=$(cd "${1:?DIR}" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "test-install: $*" >&2; exit 1; }

export GOOMBA_DOWNLOAD_URL="file://$dist"
mkdir "$tmp/user"
HOME=$tmp/user sh "$dist/install.sh" >"$tmp/log" || { cat "$tmp/log"; fail "install.sh failed"; }
cat "$tmp/log"
"$tmp/user/.local/bin/goomba" version
[ "$(ls -A "$tmp/user/.local/bin")" = goomba ] || fail "something else was left behind"
# Again, over the first, in a directory with a space.
GOOMBA_INSTALL_DIR="$tmp/a b" sh "$dist/install.sh" >/dev/null
GOOMBA_INSTALL_DIR="$tmp/a b" sh "$dist/install.sh" >/dev/null
"$tmp/a b/goomba" version >/dev/null

mkdir "$tmp/bad"
for f in "$dist"/*.tar.gz; do
	cp "$f" "$tmp/bad/"
	printf x >>"$tmp/bad/$(basename "$f")"
done
if GOOMBA_DOWNLOAD_URL="file://$tmp/bad" GOOMBA_INSTALL_DIR="$tmp/no" sh "$dist/install.sh" >"$tmp/log" 2>&1; then
	fail "a changed archive was installed"
fi
grep -q 'has sha256' "$tmp/log" || { cat "$tmp/log"; fail "a changed archive failed for another reason"; }
[ ! -e "$tmp/no" ] || fail "a changed archive left something behind"
# A script cut short anywhere must install nothing.
lines=$(wc -l <"$dist/install.sh")
for n in 20 60 90 $((lines - 1)); do
	head -n "$n" "$dist/install.sh" | GOOMBA_INSTALL_DIR="$tmp/no" sh >/dev/null 2>&1 || true
	[ ! -e "$tmp/no" ] || fail "the first $n lines alone installed something"
done
echo "test-install: OK"
