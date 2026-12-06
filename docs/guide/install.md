# Install Varve

Put the release binary on your path and check that it can read your record.

## Before you begin

Download `SHA256SUMS` and the archive for your operating system and CPU
from the same release. Keep both in your download folder.

[Varve releases](https://github.com/varveio/varve/releases)

| Operating system | amd64 (x86-64) | arm64 |
| --- | --- | --- |
| Linux | `varve_linux_amd64.tar.gz` | `varve_linux_arm64.tar.gz` |
| macOS | `varve_darwin_amd64.tar.gz` | `varve_darwin_arm64.tar.gz` |
| Windows | `varve_windows_amd64.zip` | `varve_windows_arm64.zip` |

For a build from source, see [Contributing](../../CONTRIBUTING.md#build).

## 1. Check the download

On Linux, run the check in the download folder. It reads the archive
and the checksum file before you run anything from the archive.

```bash
sha256sum -c --ignore-missing SHA256SUMS
```

On macOS, use this command in the download folder.

```bash
shasum -a 256 -c --ignore-missing SHA256SUMS
```

Continue only if the check prints `OK` for the archive you downloaded.

On Windows, open PowerShell in the download folder and set `$archive`
to your ZIP's name. The check stops if the matching checksum is missing
or differs.

```powershell
$archive = 'varve_windows_amd64.zip'
$pattern = '^[0-9a-f]{64} [ *]' + [regex]::Escape($archive) + '$'
$entry = Select-String -LiteralPath 'SHA256SUMS' -Pattern $pattern
$actual = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash
if (@($entry).Count -ne 1 -or $actual -ne ($entry.Line -split '\s+')[0]) {
    throw "Checksum verification failed for $archive"
}
```

## 2. Put Varve on your path

On Linux or macOS, substitute your archive's filename. The copy asks
before replacing an existing binary in your home directory.

```bash
mkdir varve-release &&
tar -xzf varve_linux_arm64.tar.gz -C varve-release &&
mkdir -p "$HOME/.local/bin" &&
cp -i varve-release/varve "$HOME/.local/bin/varve" &&
export PATH="$HOME/.local/bin:$PATH"
```

Add that `export` line to your shell's startup file for future sessions.

On Windows, extract into a new folder in your home directory. The script
puts that folder first on your user path and on this session's path.

```powershell
$folder = Join-Path $HOME 'varve'
if (Test-Path -LiteralPath $folder) {
    throw "Choose a new destination folder for Varve"
}
Expand-Archive -LiteralPath $archive -DestinationPath $folder -ErrorAction Stop
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $folder) {
    $userPath = ($folder, $userPath | Where-Object { $_ }) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $userPath, 'User')
}
$env:Path = "$folder;$env:Path"
```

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

## Next

- [Getting started](getting-started.md)
- Set up tab completion for your shell. [Completion reference](../reference/cli/completion.md)
- Run `varve help` for the command list and help topics. [Help reference](../reference/cli/help.md)
