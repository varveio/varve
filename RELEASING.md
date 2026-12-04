# Releasing Varve

The repository owner cuts and publishes releases by hand.

After publishing the Swath and SeekParquet tags, run
[`scripts/release/after-dependency-tags.sh`](scripts/release/after-dependency-tags.sh)
with those tags, Swath first. Review the printed diff and commit the dependency
versions, sums, notices and hard-link documentation. Once that commit is available
in the public repository, run
`scripts/release/after-dependency-tags.sh --cold-check CLONE_URL COMMIT` with
the public HTTPS clone URL and the full commit SHA as it appears there.
Proceed to the Varve tag after the anonymous embedded build and `make check`
pass.

1. Choose the release commit on `main` after the release checks pass. Create
   an annotated tag on that commit and push it to `origin`. Set
   `release_commit` to the full SHA. Use `v0.1.0` for the first release.

   ```bash
   git tag -a v0.1.0 "$release_commit" -m "Varve v0.1.0"
   git push origin refs/tags/v0.1.0
   ```

2. In Actions, run [Release dry run](.github/workflows/release.yml) with the
   full SHA of the tagged commit. The workflow calls
   [build.sh](scripts/release/build.sh) and uploads
   `varve-release-<commit-sha>`. Download and unpack that workflow artifact.
3. Check `SHA256SUMS` against all six archives: `varve_linux_<arch>.tar.gz`,
   `varve_darwin_<arch>.tar.gz`, and `varve_windows_<arch>.zip`, each for
   `amd64` and `arm64`. Use
   `sha256sum -c SHA256SUMS` or `shasum -a 256 -c SHA256SUMS` from the extracted directory.
   Verify an archive's build provenance with
   `gh attestation verify ARCHIVE --repo OWNER/REPO`,
   replacing the placeholders with the archive's filename and the GitHub
   repository that built it. A private-repository dry run carries no
   attestation.
   Check that the archives contain the executable, `README.md`, `LICENSE`,
   and `THIRD_PARTY_NOTICES`, and `NOTICE` when the repository has one. The
   [notices script](scripts/release/notices.sh) reads each binary's Go build
   metadata and includes the npm package licenses for its embedded browser
   bundle.
4. Draft a GitHub release for the existing tag and write its release notes
   in the draft by hand; no file is read for them. Attach the archives
   and `SHA256SUMS` as individual assets, then publish the draft.
