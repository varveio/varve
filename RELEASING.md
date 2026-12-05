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

1. Choose the release commit on `main` after its CI run on `main` passes.
   Pull requests skip the race job and macOS acceptance, and the Release
   workflow drafts nothing for a commit without a successful run there. Create
   an annotated tag on that commit and push it to `origin`. Set
   `release_commit` to the full SHA. Use `v0.1.0` for the first release.

   ```bash
   git tag -a v0.1.0 "$release_commit" -m "Varve v0.1.0"
   git push origin refs/tags/v0.1.0
   ```

2. The pushed tag starts the [Release](.github/workflows/release.yml)
   workflow. It builds the executables with [build.sh](scripts/release/build.sh),
   then waits for the owner to approve the `public-release` environment, which
   holds the Apple and Azure signing secrets and takes version tags only. Once
   approved it [signs](scripts/release/codesign-windows.sh) the two Windows
   executables with the company's certificate from Azure Artifact Signing,
   with a timestamp, and [signs](scripts/release/codesign-darwin.sh) the two
   macOS executables with the company's Developer ID certificate and has Apple
   notarize them, which takes a few minutes. It then writes, verifies and
   attests the archives, uploads them as the workflow artifact
   `varve-release-<commit-sha>`, and attaches them to a draft GitHub release
   for the tag. To build a commit without a tag or a draft, run the workflow
   by hand in Actions with the commit's full SHA: that run signs nothing, so its macOS and Windows
   executables are unsigned.
3. Check `SHA256SUMS` against all six archives: `varve_linux_<arch>.tar.gz`,
   `varve_darwin_<arch>.tar.gz`, and `varve_windows_<arch>.zip`, each for
   `amd64` and `arm64`. Use
   `sha256sum -c SHA256SUMS` or `shasum -a 256 -c SHA256SUMS` from the extracted directory.
   Verify an archive's build provenance with
   `gh attestation verify ARCHIVE --repo OWNER/REPO`,
   replacing the placeholders with the archive's filename and the GitHub
   repository that built it. A private-repository build carries no
   attestation.
   Check that the archives contain the executable, `README.md`, `LICENSE`,
   and `THIRD_PARTY_NOTICES`, and `NOTICE` when the repository has one. The
   [notices script](scripts/release/notices.sh) reads each binary's Go build
   metadata and includes the npm package licenses for its embedded browser
   bundle.
4. On a Mac, check the signature of a macOS archive from the draft. Download
   it with a browser and extract it in Finder: `tar` in a terminal drops the
   quarantine mark, and without the mark the last line proves nothing. The
   first run needs the network, because a bare executable carries no stapled
   notarization ticket.

   ```bash
   codesign --verify --strict --verbose=2 varve   # valid on disk; satisfies its Designated Requirement
   spctl --assess --type install --verbose varve  # accepted; source=Notarized Developer ID
   xattr -p com.apple.quarantine varve            # prints a value; "No such xattr" means the mark is gone
   ./varve version                                # runs with no Gatekeeper dialog
   ```
5. On Windows, check the signature of a Windows archive from the draft,
   extracted as the [install guide](docs/guide/install.md) says. The release
   job only checks that each signature names the company's certificate and
   carries a timestamp; it does not verify that the certificate signed the
   executable or that the timestamp is valid. This step does. SmartScreen
   may still warn on download or first run: the certificate's reputation builds
   with downloads, and the signature check does not depend on it.

   ```powershell
   Get-AuthenticodeSignature .\varve.exe | Format-List   # Status Valid; SignerCertificate CN=Varve Systems Ltd; a TimeStamperCertificate
   .\varve.exe version
   ```
6. Open the draft release, write its release notes by hand (no file is read
   for them), then publish the draft.