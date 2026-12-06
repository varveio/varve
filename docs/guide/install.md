# Install Varve

Install the `varve` binary and check that it opens your record.

## Homebrew

On macOS and Linux, install `varve` and its shell completions with Homebrew:

```bash
brew install varveio/tap/varve
```

## Release archives

Download the archive for your operating system and CPU from [Varve releases](https://github.com/varveio/varve/releases).

| Operating system | amd64 (x86-64) | arm64 |
| --- | --- | --- |
| Linux | `varve_linux_amd64.tar.gz` | `varve_linux_arm64.tar.gz` |
| macOS | `varve_darwin_amd64.tar.gz` | `varve_darwin_arm64.tar.gz` |
| Windows | `varve_windows_amd64.zip` | `varve_windows_arm64.zip` |

On Linux or macOS, download the latest release and extract `varve` into `~/.local/bin`:

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p "$HOME/.local/bin" &&
curl -fL "https://github.com/varveio/varve/releases/latest/download/varve_${OS}_${ARCH}.tar.gz" |
  tar -xz -C "$HOME/.local/bin" varve &&
export PATH="$HOME/.local/bin:$PATH"
```

Add that `export` line to your shell startup file (`~/.zshrc` or `~/.bashrc`) for future sessions.

On Windows, run this in PowerShell (replace `amd64` with `arm64` for Windows on Arm):

```powershell
$folder = Join-Path $HOME 'varve'
curl.exe -fLO https://github.com/varveio/varve/releases/latest/download/varve_windows_amd64.zip
Expand-Archive -Path varve_windows_amd64.zip -DestinationPath $folder -Force
$env:Path = "$folder;$env:Path"
```

Add `%USERPROFILE%\varve` to your user `Path` environment variable for future sessions.

## Check it worked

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

The version should match your download. A new record shows zero counts.
See the [version reference](../reference/cli/version.md)
and the [status reference](../reference/cli/status.md).

## Verify a download

To verify an archive before running it, download both the archive and `SHA256SUMS` from the same release.

On Linux:

```bash
sha256sum -c --ignore-missing SHA256SUMS
```

On macOS:

```bash
shasum -a 256 -c --ignore-missing SHA256SUMS
```

On Windows (PowerShell), compare this hash with the matching line in `SHA256SUMS`:

```powershell
Get-FileHash varve_windows_amd64.zip -Algorithm SHA256
```

## Build from source

To build `varve` with the embedded browser UI from source, see [Contributing](../../CONTRIBUTING.md#build).

## Next

- [Getting started](getting-started.md)
- Set up tab completion for your shell. [Completion reference](../reference/cli/completion.md)
- Run `varve help` for the command list and help topics. [Help reference](../reference/cli/help.md)
