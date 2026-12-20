# Release Varve

Push an annotated tag to start the [Release workflow](.github/workflows/release.yml).
A verified `vX.Y.Z-rc.N` publishes automatically as a GitHub pre-release.
A verified `vX.Y.Z` stays in draft for the owner to review and publish.
Each number is decimal, with no leading zeros.

Before the first tag using the macOS verification job, set the repository
Actions variable `APPLE_TEAM_ID` to the ten-character Team ID from the
company's Apple Developer account.

## Choose the version

A release that changes existing commands, flags, fields or machine-readable
output is a new minor version. Its notes name every such change under a heading
of their own, as [*Stability*](api/v1/spec/api/README.md#stability) requires. A
patch release fixes bugs and changes none of them. Text for people may change in
any release ([CLI stability](api/v1/spec/cli/stability.md)).

For a new minor version, set the development version to `X.Y.0-dev` in
`internal/buildinfo/buildinfo.go`, `cmd/varve/main.go`, `Makefile`,
`scripts/release/build.sh` and `CONTRIBUTING.md`. Run `make generate`: the
stability reference takes its release edition from that version. Merge the
change to the public repository before selecting the Varve commit.

## Prepare the dependencies

A Varve release uses published Swath, SeekParquet and pathshape tags. Prefer
stable tags for a final. Choose the published tags, then run the
[dependency update](scripts/release/after-dependency-tags.sh) in a clean
checkout before selecting the Varve commit.

```bash
read -rp 'Swath tag: ' swath_tag
read -rp 'SeekParquet tag: ' seekparquet_tag
read -rp 'pathshape tag: ' pathshape_tag
scripts/release/after-dependency-tags.sh "$swath_tag" "$seekparquet_tag" "$pathshape_tag"
go list -m github.com/varveio/swath github.com/varveio/seekparquet/go github.com/varveio/pathshape
git diff -- go.mod go.sum THIRD_PARTY_NOTICES
```

Review the resolved versions, sums and notices.
Commit any changes with a sign-off and merge them to the public repository.
For a final, check whether every resolved dependency version has the form
`vX.Y.Z`. If any names a candidate, say so in the release notes.

## Cut a release candidate

1. Fetch public `main` from `origin`. The example selects its tip. To release
   an earlier commit, set `release_commit` to its full SHA. Run these checks
   in Bash from the repository root.

   ```bash
   repo=varveio/varve
   tag=vX.Y.Z-rc.N
   git fetch origin main
   release_commit=$(git rev-parse 'origin/main^{commit}')
   scripts/release/main-ci.sh "$repo" "$release_commit"
   ```

   Proceed when the check prints the full SHA and a successful CI run URL.
   The commit must be on main. A push or a manual **CI** run on main for that
   exact SHA qualifies. Both run the race tests, macOS acceptance and release
   build. If a push started no CI, run **Actions → CI → Run workflow** on main
   while it still points to that commit. Verify the same commit builds from a
   clean anonymous checkout and passes `make check`.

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

3. Open **Actions → Release** and select the run for the tag. Once the build
   finishes, check the tag and commit, choose **Review deployments**, and
   approve `public-release` within a day of the build. Only the signing job
   uses this environment.

   The workflow qualifies the tag, checks full CI on main, and builds six
   executables stamped with the tag. After approval it signs and timestamps
   both Windows executables with Azure Artifact Signing and has Apple notarize
   both signed Darwin executables. It packs the archives, checks their contents
   and attests the archives and `SHA256SUMS`.

   Before drafting, two secret-free runners check the executables from the
   packed archives. On macOS, `codesign` strictly verifies each signature,
   requires Apple's `notarized` result with online ticket lookup enabled, and
   reports a TeamIdentifier that must match `APPLE_TEAM_ID`. The quarantined
   first launch is a separate check under **Cut a final**.

   On Windows, both architectures must have an embedded Authenticode signature
   with status `Valid` under the runner's trust policy, the full signer subject
   `CN=Varve Systems Ltd, O=Varve Systems Ltd, L=Tel Aviv, C=IL` and a
   timestamp certificate. Signing requests an RFC 3161 timestamp. If the Azure
   profile's chain is untrusted on the runner, verification fails before draft.
   Microsoft documents how Windows obtains the root in the
   [Artifact Signing FAQ](https://learn.microsoft.com/en-us/azure/artifact-signing/faq).

4. Wait for **publish-rc** to succeed. The workflow generates notes from the
   greatest lower published version. It downloads the draft assets, checks the
   exact seven files against the build, and verifies every attestation against
   this workflow, tag and commit. Immediately before publication it resolves the
   remote tag to the built SHA again. The pre-release is titled `Varve <tag>`.
   Its install link, Swath build version and Windows signing status precede the
   generated notes.

## Check the public download

On Linux, use the `repo`, `tag` and `release_commit` from the qualification
step. The downloads use a version-specific public URL and send no GitHub
credentials. Attestation lookup uses a GitHub CLI login with public read access.
The owner published `v0.1.0-rc.1` manually on 5 December 2026 before a tester
could download it. This subshell stops at the first failure and returns to
your original directory.

```bash
(
  set -e
  download=$(mktemp -d)
  cd "$download"
  base="https://github.com/$repo/releases/download/$tag"
  for file in SHA256SUMS varve_{linux,darwin}_{amd64,arm64}.tar.gz varve_windows_{amd64,arm64}.zip; do
    curl -q -fLSs "$base/$file" -o "$file"
  done
  sha256sum -c SHA256SUMS
  for file in SHA256SUMS varve_*.tar.gz varve_*.zip; do
    gh attestation verify "$file" --repo "$repo" \
      --signer-workflow "$repo/.github/workflows/release.yml" \
      --source-ref "refs/tags/$tag" --source-digest "$release_commit"
  done
  case $(uname -m) in
    x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "No Varve Linux archive for $(uname -m)" >&2; exit 2 ;;
  esac
  tar -xzf "varve_linux_${arch}.tar.gz" varve
  ./varve version
)
```

Expect six checksum `OK` lines and seven successful attestations. Check the
reported version and short commit against the pushed tag and SHA.

## Cut a final

1. Prepare the dependencies. Follow steps 1–3 under **Cut a release
   candidate**, setting `tag=vX.Y.Z` before tagging.
   RC and final tags can name the same qualified commit.
2. Wait for **verify** to succeed. Open the draft in **Releases**. Its
   pre-release box is clear. GitHub generates notes from the previous lower
   published stable release. For the first final after published candidates,
   the draft starts with the full tagged commit history, followed by GitHub's
   generated notes. GitHub chooses the base for that generated section and
   may link the changelog from the latest candidate. If there are no published
   releases yet, the draft contains GitHub's generated notes alone.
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

A release needs no website change. The site renders this repository's docs
from `main` at build time, and its install steps and these docs download from
`/releases/latest/download/…`, which GitHub points at the newest published
stable release.

Share the tag-specific release or asset URL for a candidate: `/releases/latest`
never points at one.

## Update the Homebrew tap

After publishing a final, update `Formula/varve.rb` in
[`varveio/homebrew-tap`](https://github.com/varveio/homebrew-tap): the four
archive URLs, and their digests from the release's `SHA256SUMS`. Open a pull
request there; the tap's README describes its checks. A candidate needs no
tap change.

## Recover a failed release

- **Failed run.** In **Actions → Release**, open the original tag run and read
  the first failing step. If publication timed out and the release is already
  public, follow **Check the public download**. If the release is still a draft
  or absent and the failure was transient, choose **Re-run failed jobs** while
  the inputs to that job are available. This reuses successful jobs and resumes
  a partial draft when its existing uploads are complete and byte-identical.
- **Expired artifacts or late approval.** Unsigned and signed package artifacts
  are retained for **one day** each. Approving signing more than about 24 hours
  after the build fails when signing tries to download the expired packages.
  The packed archives and downloaded draft-asset copies are retained for
  **seven days** each. If a required artifact has expired, discard any draft
  as described below, choose **Re-run all jobs** on the original run, and
  approve signing again after the new build. A full rerun re-signs and
  timestamps both Darwin and Windows executables, changing the signed bytes,
  their archives and `SHA256SUMS`.
- **Incomplete or mismatched upload.** A missing file can be uploaded on retry.
  An asset stuck in `starter`, a different digest or an unexpected filename
  stops the draft job. Discard the draft and its assets, select **Re-run all
  jobs** on the original run, and approve the fresh build for signing.
- **Wrong tag or wrong bytes.** Stop the run and discard any draft for the tag.
  Leave the Git tag in place. Never delete and re-push a published tag.
  Qualify the correct commit and cut the next RC number. For a bad final,
  use a new patch version. If the release is already public, leave it in place
  and use the new version for the correction.
- **Discard a draft.** Cancel any active Release run for this tag and wait for
  it to stop. Under **Releases**, open the matching draft, verify its tag and
  **Draft** status, choose the trash icon, and confirm deletion of the draft
  and its assets. Keep the Git tag. To rehearse on a commit, use **Actions →
  Release → Run workflow** with its full SHA. The unsigned archives are in the
  run artifacts.
