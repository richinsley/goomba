# Releases

## Verify a release

Each release holds one archive per platform, `SHA256SUMS` and `install.sh`,
which has the same digests written into it. The archives are built by
[a GitHub workflow](../.github/workflows/release.yml), never on somebody's
machine, and GitHub signs a statement of which commit and workflow made them.
With the [GitHub CLI](https://cli.github.com):

```sh
gh attestation verify goomba-v0.2.0-linux-64.tar.gz --repo richinsley/goomba
```

You need not trust GitHub's build either. The same commit and the same Go
version give the same files, byte for byte, on any machine:

```sh
git clone https://github.com/richinsley/goomba && cd goomba
git checkout v0.2.0
scripts/build-release.sh v0.2.0 /tmp/goomba-v0.2.0
```

Compare the archives unzipped, since gzip itself compresses differently from
one machine to the next, and with it the digests in `SHA256SUMS`:

```sh
gzip -dc goomba-v0.2.0-linux-64.tar.gz | sha256sum
```

`goomba version` in the released program names the Go version to use.

What `install.sh` checks protects you from a damaged or exchanged archive. It
cannot protect you from an exchanged `install.sh`: for that, verify the archive
as above.

## Make a release

1. Give `CHANGELOG.md` a section headed `## vX.Y.Z`. It becomes the release's
   description.
2. Check that the Go version in `.github/workflows/release.yml` is the current
   patch release, and that `govulncheck ./...` finds nothing with it: the
   programs contain that Go's standard library.
3. Merge to `main` and wait for CI, which also builds a trial release and runs
   its `install.sh`.
4. Tag that commit and push the tag:

   ```sh
   git tag -a vX.Y.Z -m vX.Y.Z
   git push origin vX.Y.Z
   ```

The workflow runs the gate, builds, installs on Linux and macOS, and only then
publishes. A tag cannot be taken back: Go's module proxy keeps it for good. If
something is wrong, release the next version.
