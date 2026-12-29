#Requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$ForwardArgs
)

$ErrorActionPreference = "Stop"

$RepoDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$BinDir = Join-Path $RepoDir "bin"
$BinPath = Join-Path $BinDir "envctl.exe"
$UserBin = Join-Path $env:LOCALAPPDATA "envctl\bin"

$Arch = if ([Environment]::Is64BitOperatingSystem) {
    if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else { "386" }

Write-Host "[envctl] Bootstrap starting on windows/$Arch (repo: $RepoDir)"

$Prebuilt = Join-Path $RepoDir "dist\envctl-windows-$Arch.exe"
$GoCmd = Get-Command go -ErrorAction SilentlyContinue

if ($GoCmd) {
    Write-Host "[envctl] Building binary using $($GoCmd.Source) (offline vendored build)..."
    New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
    Push-Location $RepoDir
    try {
        & $GoCmd.Source build -mod=vendor -trimpath -o $BinPath ./cmd/envctl
    } finally {
        Pop-Location
    }
} elseif (Test-Path $Prebuilt) {
    New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
    Copy-Item -Force $Prebuilt $BinPath
} elseif (-not (Test-Path $BinPath)) {
    Write-Error "Go toolchain not found and no prebuilt binary at $Prebuilt. Install Go (e.g. 'winget install GoLang.Go' or 'scoop install go') and re-run."
    exit 1
}

New-Item -ItemType Directory -Force -Path $UserBin | Out-Null
Copy-Item -Force $BinPath (Join-Path $UserBin "envctl.exe")

# Ensure UserBin is in current session PATH and persistent User PATH.
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not $userPath) { $userPath = "" }
$parts = @($userPath -split ";" | Where-Object { $_ -ne "" })
if ($parts -notcontains $UserBin) {
    [Environment]::SetEnvironmentVariable("Path", (($parts + $UserBin) -join ";"), "User")
    Write-Host "[envctl] Added $UserBin to User PATH."
}
if (($env:PATH -split ";") -notcontains $UserBin) {
    $env:PATH = "$UserBin;$env:PATH"
}
$env:ENVCTL_REPO = $RepoDir

if ($ForwardArgs -and $ForwardArgs.Count -gt 0) {
    & $BinPath @ForwardArgs
    exit $LASTEXITCODE
} else {
    Write-Host "[envctl] Ready! Suggested next steps:"
    Write-Host "  envctl status                     # Inspect system"
    Write-Host "  envctl adopt                      # Adopt already-installed tools"
    Write-Host "  envctl apply --profile windows    # Install Windows profile + configs + PowerShell env"
}
