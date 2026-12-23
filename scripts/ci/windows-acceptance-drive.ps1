# Makes V:, a 4 GiB NTFS drive in a VHD, with an empty V:\tmp, for the
# acceptance scenarios on a Windows runner.
#
# The scenarios that list a whole mount need a small one that every entry
# of can be read. The runner's C: has too many entries, and its D: has one
# that the job cannot read. Windows gives every NTFS drive a System Volume
# Information that only SYSTEM can read, and its storage service writes
# WPSettings.dat into each drive it sees mounted, and can hold it.
#
# The storage service starts when a drive arrives, so stopping it does not
# keep it from the new drive. The job disables it first, and it stays
# disabled: started later, it would write into the drive under a scenario.
# The drive is the job's own, so the job gives itself the folder.
$ErrorActionPreference = 'Stop'

$vhd = Join-Path $env:RUNNER_TEMP 'acceptance.vhdx'
$script = Join-Path $env:RUNNER_TEMP 'acceptance-disk.txt'
@(
    "create vdisk file=`"$vhd`" maximum=4096 type=expandable"
    'attach vdisk'
    'create partition primary'
    'format fs=ntfs quick label=acceptance'
    'assign letter=V'
) | Set-Content -Encoding ascii $script

Set-Service StorSvc -StartupType Disabled
Stop-Service StorSvc -Force
diskpart /s $script
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$svi = 'V:\System Volume Information'

# Found says what is known of a path that would not open: the service's
# state, whether the path is still there, who owns it and may read it, and
# whether it opens when every kind of sharing is allowed.
function Found([string]$path) {
    $service = Get-Service StorSvc
    $lines = @("StorSvc is $($service.Status), start type $($service.StartType)")
    if (-not (Test-Path -LiteralPath $path)) {
        return $lines + "$path is no longer there"
    }
    try {
        $item = Get-Item -LiteralPath $path -Force
        $lines += "$path has attributes $($item.Attributes)"
    } catch {
        $lines += "$path has no readable attributes: $($_.Exception.Message)"
    }
    try {
        $acl = Get-Acl -LiteralPath $path
        $lines += "owner $($acl.Owner)"
        $lines += $acl.Access | ForEach-Object { "$($_.AccessControlType) $($_.IdentityReference) $($_.FileSystemRights)" }
    } catch {
        $lines += "its ACL cannot be read: $($_.Exception.Message)"
    }
    if (Test-Path -LiteralPath $path -PathType Leaf) {
        try {
            $share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete
            [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, $share).Dispose()
            $lines += 'it opens when every kind of sharing is allowed'
        } catch {
            $lines += "it does not open with every kind of sharing allowed: $($_.Exception.Message)"
        }
    }
    return $lines
}

# Every file there must open: one that does not leaves every listing of the
# drive short. With the service disabled nothing writes there, so one try
# is made, and a failure says what it found.
if (Test-Path -LiteralPath $svi) {
    $at = $svi
    try {
        takeown /f $svi /a /r /d y | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "takeown exited with $LASTEXITCODE" }
        icacls $svi /grant 'Administrators:(OI)(CI)F' /t /q
        if ($LASTEXITCODE -ne 0) { throw "icacls exited with $LASTEXITCODE" }
        $files = @(Get-ChildItem -LiteralPath $svi -Force -Recurse -File)
        foreach ($file in $files) {
            $at = $file.FullName
            [IO.File]::ReadAllBytes($at) | Out-Null
        }
        Write-Host "$svi holds $($files.Count) files, each read: $($files.Name -join ', ')"
    } catch {
        $failure = "cannot read ${at}: $($_.Exception.Message)"
        Found $at | ForEach-Object { Write-Host $_ }
        throw $failure
    }
} else {
    Write-Host "$svi was not made"
}

New-Item -ItemType Directory 'V:\tmp' | Out-Null
