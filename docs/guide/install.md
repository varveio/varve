# Install Varve

Install the `varve` binary and check that it opens your record.

## 1. Install Varve

### Homebrew (macOS and Linux)

On macOS and Linux, install `varve` and its shell completions with Homebrew:

```bash
brew install varveio/tap/varve
```

The `varve` package on PyPI is unrelated. Do not install it with `pip`.

### Shell installer (Linux and macOS, without Homebrew)

This downloads the latest release archive and `SHA256SUMS`, verifies the checksum, tests the binary, and installs `varve` into `~/.local/bin` without `sudo`.
It replaces any existing `~/.local/bin/varve`.

```bash
curl -fsSL https://varve.io/install.sh | sh
```

To install a specific release or choose another directory, set `VARVE_VERSION` or `VARVE_INSTALL_DIR` on `sh` (for example `curl -fsSL https://varve.io/install.sh | VARVE_VERSION=v0.3.0 sh`).
Add `export PATH="$HOME/.local/bin:$PATH"` to your shell startup file (`~/.zshrc` or `~/.bashrc`), and run it in your current shell before checking `varve version`, if `~/.local/bin` is not already on your `PATH`.

### Release archive (manual download, or Windows)

Download the archive for your operating system and CPU from [Varve releases](https://github.com/varveio/varve/releases).
To build with the embedded browser UI from source instead, see [Contributing](../../CONTRIBUTING.md#build).

| Operating system | amd64 (x86-64) | arm64 |
| --- | --- | --- |
| Linux | `varve_linux_amd64.tar.gz` | `varve_linux_arm64.tar.gz` |
| macOS | `varve_darwin_amd64.tar.gz` | `varve_darwin_arm64.tar.gz` |
| Windows | `varve_windows_amd64.zip` | `varve_windows_arm64.zip` |

On Windows (PowerShell), this downloads the latest release and extracts it into `%USERPROFILE%\varve`.
It overwrites existing files in that folder and skips checksum verification.

```powershell
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$zip = Join-Path $env:TEMP "varve_windows_$arch.zip"
$folder = Join-Path $HOME 'varve'
curl.exe -fL "https://github.com/varveio/varve/releases/latest/download/varve_windows_$arch.zip" -o $zip
if ($LASTEXITCODE -ne 0) { throw "Download failed" }
Expand-Archive -LiteralPath $zip -DestinationPath $folder -Force
Remove-Item -LiteralPath $zip
$env:Path = "$folder;$env:Path"
```

For future sessions, add `%USERPROFILE%\varve` to your user `Path` in Windows Settings (*Edit environment variables for your account*).

### Verify a download (optional)

To verify an archive before extracting it, download both the archive and `SHA256SUMS` from the same tagged release.

On Linux:

```bash
sha256sum -c --ignore-missing SHA256SUMS
```

On macOS:

```bash
shasum -a 256 -c --ignore-missing SHA256SUMS
```

On Windows (PowerShell, substitute `arm64` on Windows on Arm):

```powershell
$archive = 'varve_windows_amd64.zip'
$want = (Select-String -LiteralPath SHA256SUMS -Pattern " $archive$").Line.Split()[0]
if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne $want) { throw "Checksum mismatch" }
```

## Check it worked

If an earlier release wrote your record, the first command of this release that opens it, other than a read-only server, upgrades it in place.
Earlier releases cannot open it after that, so [back up the record](backup.md) first if you might go back.
Stop any `varve ui` or `varve serve` of the earlier release before the first command of this release.
Such a server keeps answering after the upgrade, but its writes do not follow the rules of the upgraded record.
For example, a path it registers that this release registered automatically stays automatic, so a later `varve inventory analyze` can remove it.

Check the build you are running and which record it opened.

<!-- example: seed=empty -->
```console
$ varve version
varve …
commit: …
built: …
https://varve.io
$ varve status
Record:   …
Machine:  none yet
Here:     not in a recorded Filesystem
Record contains 0 Filesystems, 0 Buckets, 0 registered paths
To see this machine's disks, run varve machine mounts.
```

Compare the version with the latest tag on the releases page. A new record shows zero counts.
See the [version reference](../reference/cli/version.md)
and the [status reference](../reference/cli/status.md).

## Next

- [Getting started](getting-started.md)
- Set up tab completion for your shell. [Completion reference](../reference/cli/completion.md)
- Run `varve help` for the command list and help topics. [Help reference](../reference/cli/help.md)
