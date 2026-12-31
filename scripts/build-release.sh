#!/usr/bin/env bash
# build-release.sh VERSION OUTDIR builds what a GitHub release holds: one
# archive per platform, SHA256SUMS, and install.sh with the version and the
# digests filled in. HEAD must be tagged VERSION and the tree clean: Go stamps
# the program with the version it finds there. The same commit and the same Go
# give the same tar files; gzip may compress them differently elsewhere.
set -euo pipefail
export GOTOOLCHAIN=local CGO_ENABLED=0 GOFLAGS=
version=${1:?VERSION}
out=${2:?OUTDIR}
cd "$(git rev-parse --show-toplevel)"
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "bad version $version" >&2; exit 1; }
[ "$(git rev-parse "refs/tags/$version^{commit}")" = "$(git rev-parse HEAD)" ] || { echo "HEAD is not $version" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "the tree is not clean" >&2; exit 1; }
golicense=$(go env GOROOT)/LICENSE
[ -f "$golicense" ] || golicense=$(go env GOROOT)/../LICENSE # Homebrew
[ -f "$golicense" ] || { echo "Go's LICENSE is not in $(go env GOROOT)" >&2; exit 1; }
mkdir -p "$out"
out=$(cd "$out" && pwd)
[ -z "$(ls -A "$out")" ] || { echo "$out is not empty" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

while read -r plat goos goarch; do
	GOOS=$goos GOARCH=$goarch go build -trimpath -ldflags='-s -w' -o "$work/$plat/goomba" ./cmd/goomba
	stamped=$(go version -m "$work/$plat/goomba" | awk '$1 == "mod" { print $3 }')
	[ "$stamped" = "$version" ] || { echo "$plat is stamped $stamped, not $version" >&2; exit 1; }
	# The licenses of everything compiled in go with the program.
	{
		echo "goomba contains Go's standard library and these modules."
		printf '\n%s\n\n' "================ Go $(go env GOVERSION)"
		cat "$golicense"
		GOOS=$goos GOARCH=$goarch go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/goomba | sort -u |
			while read -r mod ver dir; do
				printf '\n%s\n\n' "================ $mod $ver"
				cat "$dir/LICENSE"
			done
	} >"$work/$plat/THIRD_PARTY_LICENSES"
	cp LICENSE NOTICE README.md "$work/$plat/"
done <<'PLATFORMS'
linux-64 linux amd64
linux-aarch64 linux arm64
osx-64 darwin amd64
osx-arm64 darwin arm64
PLATFORMS

python3 -I - "$version" "$work" "$out" "$(git show -s --format=%ct HEAD)" <<'PY'
import gzip, hashlib, io, pathlib, sys, tarfile
version, work, out, mtime = sys.argv[1], pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]), int(sys.argv[4])
sums = ""
for d in sorted(work.iterdir()):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w", format=tarfile.USTAR_FORMAT) as tar:
        for f in sorted(d.iterdir()):
            info = tarfile.TarInfo("goomba/" + f.name)
            info.size, info.mtime = f.stat().st_size, mtime
            info.mode = 0o755 if f.name == "goomba" else 0o644
            with f.open("rb") as r:
                tar.addfile(info, r)
    name = f"goomba-{version}-{d.name}.tar.gz"
    data = gzip.compress(buf.getvalue(), 9, mtime=0)
    (out / name).write_bytes(data)
    sums += f"{hashlib.sha256(data).hexdigest()}  {name}\n"
(out / "SHA256SUMS").write_text(sums)
script = pathlib.Path("scripts/install.sh").read_text()
for key, value in (("'@VERSION@'", version), ("'@SHA256SUMS@'", sums.strip())):
    if script.count(key) != 1:
        sys.exit(f"scripts/install.sh: {key} is there {script.count(key)} times")
    script = script.replace(key, f"'{value}'")
(out / "install.sh").write_text(script)
(out / "install.sh").chmod(0o755)
PY
cat "$out/SHA256SUMS"
