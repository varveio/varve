# Makes V:, a 4 GiB NTFS drive in a VHD, with an empty V:\tmp, for the
# acceptance scenarios on a Windows runner.
#
# The scenarios that list a whole mount need a small one that every entry
# of can be read. The runner's C: has too many entries, and its D: has one
# that the job cannot read. Windows gives every NTFS drive a System Volume
# Information that only SYSTEM can read, and its storage service writes
# WPSettings.dat into each drive it sees mounted. The drive is the job's
# own, so the job stops the service and gives itself the folder.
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

Stop-Service StorSvc -Force
diskpart /s $script
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$svi = 'V:\System Volume Information'

# Every file there must open: one that does not leaves every listing of the
# drive short. Windows can still add or hold a file after the folder is
# taken, so a try that fails is made again from the start, and only a try
# that takes the folder and reads every file in it passes.
$tries = 5
for ($try = 1; ; $try++) {
    $at = $svi
    try {
        takeown /f $svi /a /r /d y | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "takeown exited with $LASTEXITCODE" }
        icacls $svi /grant 'Administrators:(OI)(CI)F' /t /q
        if ($LASTEXITCODE -ne 0) { throw "icacls exited with $LASTEXITCODE" }
        foreach ($file in Get-ChildItem -Force -Recurse $svi -File) {
            $at = $file.FullName
            [IO.File]::ReadAllBytes($at) | Out-Null
        }
        break
    } catch {
        $failure = "try $try of ${tries}: cannot read ${at}: $($_.Exception.Message)"
        if ($try -eq $tries) { throw $failure }
        Write-Host $failure
        Start-Sleep -Seconds 1
    }
}

New-Item -ItemType Directory 'V:\tmp' | Out-Null
