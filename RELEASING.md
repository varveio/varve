# Release Varve

Push an annotated tag to start the [Release workflow](.github/workflows/release.yml).
A verified `vX.Y.Z-rc.N` publishes automatically as a GitHub pre-release.
A verified `vX.Y.Z` stays in draft for the owner to review and publish.
Each number is decimal, with no leading zeros.

## Prepare the dependencies

A Varve candidate may use a published Swath candidate. A Varve final requires a
published stable Swath tag. Choose the published Swath and SeekParquet tags,
then run the [dependency update](scripts/release/after-dependency-tags.sh) in a
clean checkout before selecting the Varve commit.

```bash
read -rp 'Swath tag: ' swath_tag
read -rp 'SeekParquet tag: ' seekparquet_tag
scripts/release/after-dependency-tags.sh "$swath_tag" "$seekparquet_tag"
go list -m github.com/varveio/swath github.com/varveio/seekparquet/go
git diff -- go.mod go.sum THIRD_PARTY_NOTICES docs/internals/hard-links.md
```

Review the resolved versions, sums, notices and hard-link documentation.
Commit any changes with a sign-off and merge them to the public repository.
For a final, confirm that the resolved Swath version has the form `vX.Y.Z`.

## Cut a release candidate

1. Fetch public `main` from `origin`. The example selects its tip. To release
   an earlier commit, set `release_commit` to its full SHA. Run these checks
   in Bash from the repository root.

   ```bash
   repo=varveio/varve
   tag=v0.1.0-rc.2
   git fetch origin main
   release_commit=$(git rev-parse 'origin/main^{commit}')
   git merge-base --is-ancestor "$release_commit" origin/main
   gh run list --repo "$repo" --workflow ci.yml --branch main --event push \
     --commit "$release_commit" --limit 1 --json headSha,conclusion,url
   ```

   Proceed only when the ancestry check succeeds and the run shows the exact SHA
   with `conclusion` equal to `success`. Push CI includes the race tests, macOS
   acceptance and release build. Verify the same commit builds from a clean
   anonymous checkout and passes `make check`.

   ```bash
   scripts/release/after-dependency-tags.sh --cold-check \
     https://github.com/varveio/varve.git "$release_commit"
   ```

2. Qualify the commit **before pushing the tag**. A Go module proxy can cache
   that version as soon as the tag is visible, even while the GitHub release
   is a draft. `go install github.com/varveio/varve/cmd/varve@latest` prefers
   a stable version and can select a candidate when no stable version exists.

   ```bash
   git tag -a "$tag" "$release_commit" -m "Varve $tag"
   git push origin "refs/tags/$tag"
   ```

3. Open **Actions → Release** and select the run for the tag. Check its tag
   and commit, choose **Review deployments**, and approve `public-release`.
   Only the signing job uses this environment.

   The workflow qualifies the tag, checks push CI, and builds six executables
   stamped with the tag. After approval it signs and timestamps both Windows
   executables with Azure Artifact Signing and has Apple notarize both signed
   Darwin executables. It packs the archives, checks their contents and attests
   the archives and `SHA256SUMS`.

   A secret-free Mac verifies both Darwin signatures and checks notarization
   before the workflow creates a draft.

4. Wait for **publish-rc** to succeed. The workflow generates notes from the
   greatest lower published version. It downloads the draft assets, checks the
   exact seven files against the build, and verifies every attestation against
   this workflow, tag and commit. It publishes the verified draft as a pre-release.

## Check the public download

Use a fresh directory on Linux and a version-specific download URL. These
`curl` commands send no GitHub credentials. The owner had to publish
`v0.1.0-rc.1` manually on 5 December 2026 before a tester could download it.

```bash
download=$(mktemp -d) && cd "$download"
base="https://github.com/$repo/releases/download/$tag"
for file in SHA256SUMS varve_{linux,darwin}_{amd64,arm64}.tar.gz varve_windows_{amd64,arm64}.zip; do
  curl -q -fLSs "$base/$file" -o "$file" || exit 1
done
sha256sum -c SHA256SUMS
```

Expect six `OK` lines. Use a GitHub CLI login with public read access for
attestation lookup. Each of the seven verifications must succeed.

```bash
for file in SHA256SUMS varve_*.tar.gz varve_*.zip; do
  gh attestation verify "$file" --repo "$repo" \
    --signer-workflow "$repo/.github/workflows/release.yml" \
    --source-ref "refs/tags/$tag" --source-digest "$release_commit" || exit 1
done
arch=$(go env GOHOSTARCH)
tar -xzf "varve_linux_${arch}.tar.gz" varve
./varve version
```

Check the reported version and short commit against the pushed tag and SHA.
Return to the repository root before cutting another release.

## Cut a final

1. Prepare the stable dependencies. Follow steps 1–3 under **Cut a release
   candidate**, setting `tag=v0.1.0` (or the intended final) before tagging.
   RC and final tags can name the same qualified commit.
2. Wait for **verify** to succeed. Open the draft in **Releases**. Its
   pre-release box is clear. GitHub generates notes from the previous lower
   published stable release. With no eligible predecessor the starting point
   is the full history, including for the first final after several candidates.
3. Check Gatekeeper on a real Mac. Sign in as the owner, download the matching
   Darwin archive from the draft **in a browser**, and extract it **in Finder**.
   Terminal extraction can drop quarantine. Keep the Mac online for first launch
   so Gatekeeper can fetch the notarization ticket for the bare executable.

   ```bash
   codesign --verify --strict --verbose=2 varve   # valid on disk; satisfies its Designated Requirement
   spctl --assess --type install --verbose varve  # accepted; source=Notarized Developer ID
   xattr -p com.apple.quarantine varve            # prints a value; "No such xattr" means the mark is gone
   ./varve version                                # runs with no Gatekeeper dialog
   ```

4. On Windows, extract the matching archive from the draft and check
   Authenticode. Look for `Valid`, a signer of `CN=Varve Systems Ltd` and a
   timestamp certificate. SmartScreen can warn while a new certificate builds
   reputation. See the [install guide](docs/guide/install.md).

   ```powershell
   Get-AuthenticodeSignature .\varve.exe | Format-List
   .\varve.exe version
   ```

5. Edit the generated notes for users. Confirm the tag, seven assets and clear
   pre-release box, then choose **Publish release**. Repeat **Check the public
   download** with the final tag.

## Update the website

Redeploy the website after publication. The site renders this repository's docs
at build time. For a final, set `VARVE_DOCS_REF` to the exact final tag in the
website build environment before redeploying. Open [varve.io/docs](https://varve.io/docs)
and check a page against the released revision.

Share the tag-specific release or asset URL for a candidate. GitHub reserves
`/releases/latest` and `/releases/latest/download/…` for a published stable
release. Until the first stable release, those URLs have no stable target.

## Recover a failed release

- **Failed job.** Read the first failing step. For a transient failure, choose
  **Re-run failed jobs** on the original run while its artifacts are retained.
  This reuses successful signing and packaging. The draft job compares every
  existing asset and uploads only missing files. Different bytes, unexpected
  assets, an incomplete asset or a published release stop the retry. Re-signing
  can change the Darwin bytes.
- **Wrong tag or wrong bytes.** Leave every pushed tag in place. Never delete
  and re-push a published tag. Fix and qualify a new commit, then cut the next
  candidate number. For a bad final, choose a new patch version.
- **Abandoned draft.** Stop active release runs for the tag. Open the draft
  under **Releases**, confirm the tag and draft status, then discard the draft
  and its assets. Keep the Git tag. A disposable rehearsal can use **Actions →
  Release → Run workflow** with a full commit SHA. That path builds unsigned
  archives and leaves the results in the run artifacts.
