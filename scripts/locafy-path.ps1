<#
.SYNOPSIS
  Makes locafy-cli runnable from any folder, or undoes that change.

.DESCRIPTION
  Adds this repository's bin folder to the current user's Path, so a new
  terminal finds locafy-cli.exe without a full path. The change is per user and
  does not need administrator rights. -Remove takes the same entry out again and
  leaves every other Path entry as it was.

.EXAMPLE
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/locafy-path.ps1

.EXAMPLE
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts/locafy-path.ps1 -Remove
#>
param([switch]$Remove)

$ErrorActionPreference = 'Stop'

$bin = (Resolve-Path (Join-Path $PSScriptRoot '..\bin')).Path
$current = [Environment]::GetEnvironmentVariable('Path', 'User')
if ($null -eq $current) { $current = '' }

# Keep every other entry exactly as written: a Path value can hold variables
# such as %USERPROFILE% that must not be expanded and saved back.
$entries = @($current -split ';' | Where-Object { $_.Trim() -ne '' })
$present = @($entries | Where-Object { $_.TrimEnd('\') -ieq $bin.TrimEnd('\') })

if ($Remove) {
    if ($present.Count -eq 0) {
        Write-Output "locafy-cli is not on your Path; nothing to remove."
        exit 0
    }
    $kept = @($entries | Where-Object { $_.TrimEnd('\') -ine $bin.TrimEnd('\') })
    [Environment]::SetEnvironmentVariable('Path', ($kept -join ';'), 'User')
    Write-Output "Removed from your user Path: $bin"
    Write-Output "Open a new terminal for the change to take effect."
    exit 0
}

if ($present.Count -gt 0) {
    Write-Output "Already on your user Path: $bin"
    Write-Output "Open a new terminal if locafy-cli is still not found."
    exit 0
}

$updated = (@($entries) + $bin) -join ';'
[Environment]::SetEnvironmentVariable('Path', $updated, 'User')

Write-Output "Added to your user Path: $bin"
Write-Output "Path length is now $($updated.Length) characters."
Write-Output "Open a new terminal, then run: locafy-cli status"
Write-Output "To undo: powershell -NoProfile -ExecutionPolicy Bypass -File scripts/locafy-path.ps1 -Remove"
