#Requires -Version 5.1
<#
.SYNOPSIS
    Installs the redalert CLI from a GitHub release, verifying its SHA-256 checksum first.

.DESCRIPTION
    Downloads redalert_<version>_windows_amd64.zip and checksums.txt, compares the archive's
    SHA-256 (Get-FileHash) with its checksums.txt entry, and aborts before extracting or
    installing anything on a mismatch. On success, installs redalert.exe to
    %LOCALAPPDATA%\Programs\redalert\bin and adds that directory to the user PATH if missing.

    Only windows/amd64 is published. ARM64 Windows is not supported.

.PARAMETER Version
    Version to install, with or without a leading "v". Default: latest release.
    The REDALERT_VERSION environment variable is used when this is left as "latest".

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File scripts\install.ps1

.NOTES
    Environment override: REDALERT_BASE_URL serves the archive and checksums.txt
    (for local testing). It must use https://, or http:// for localhost/127.0.0.1 only.
#>
param(
    [string]$Version = 'latest'
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Repo = 'redalertbotai/cli'
$BinaryName = 'redalert.exe'

function Stop-Install {
    param([string]$Message)
    throw "redalert installer: $Message"
}

# --- Platform detection -----------------------------------------------------

$arch = $env:PROCESSOR_ARCHITECTURE
if ($env:PROCESSOR_ARCHITEW6432) {
    # 32-bit PowerShell running on 64-bit Windows reports the real architecture here.
    $arch = $env:PROCESSOR_ARCHITEW6432
}
if ($arch -ne 'AMD64') {
    Stop-Install "unsupported architecture '$arch'. Only Windows AMD64 is published; ARM64 is not supported."
}

# --- Version resolution -----------------------------------------------------

if ($Version -eq 'latest' -and $env:REDALERT_VERSION) {
    $Version = $env:REDALERT_VERSION
}

if ([string]::IsNullOrWhiteSpace($Version) -or $Version.Trim() -eq 'latest') {
    try {
        $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" `
            -Headers @{ Accept = 'application/vnd.github+json'; 'User-Agent' = 'redalert-install.ps1' }
    }
    catch {
        Stop-Install "could not resolve the latest release from the GitHub API. Pass -Version explicitly (e.g. -Version 1.0.0). Details: $($_.Exception.Message)"
    }
    $Version = [string]$release.tag_name
    if ([string]::IsNullOrEmpty($Version)) {
        Stop-Install 'the GitHub API did not return a tag_name for the latest release; pass -Version explicitly.'
    }
}

# GoReleaser's {{ .Version }} is the tag without its leading "v".
$VersionNum = $Version.Trim() -replace '^[vV]', ''
if ($VersionNum -notmatch '^[0-9A-Za-z.+_-]+$') {
    Stop-Install "invalid version '$Version'."
}

# --- Download location ------------------------------------------------------

$baseUrl = $env:REDALERT_BASE_URL
if ([string]::IsNullOrWhiteSpace($baseUrl)) {
    $baseUrl = "https://github.com/$Repo/releases/download/v$VersionNum"
}
$baseUrl = $baseUrl.TrimEnd('/')
if ($baseUrl -notmatch '^(https://|file://|http://(127\.0\.0\.1|localhost)(:\d+)?/)') {
    Stop-Install "REDALERT_BASE_URL must use https (http is allowed only for localhost or 127.0.0.1): $baseUrl"
}

$archiveName = "redalert_${VersionNum}_windows_amd64.zip"

$localAppData = $env:LOCALAPPDATA
if ([string]::IsNullOrWhiteSpace($localAppData)) {
    Stop-Install 'LOCALAPPDATA is not set; cannot determine the install directory.'
}
$installDir = Join-Path $localAppData 'Programs\redalert\bin'

# --- Download, verify, extract and install ----------------------------------

$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ('redalert-install-' + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null

try {
    $archivePath = Join-Path $tmpDir $archiveName
    $checksumsPath = Join-Path $tmpDir 'checksums.txt'
    $extractDir = Join-Path $tmpDir 'extract'

    Write-Host "Installing redalert $VersionNum (windows/amd64)"
    Write-Host "Downloading $archiveName"
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/$archiveName" -OutFile $archivePath
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/checksums.txt" -OutFile $checksumsPath

    # Find the expected SHA-256 for the archive in checksums.txt ("<hash>  <file>" per line).
    $expected = $null
    $entryCount = 0
    foreach ($line in Get-Content -LiteralPath $checksumsPath) {
        if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(\S+)\s*$') {
            if ($Matches[2] -eq $archiveName) {
                $expected = $Matches[1]
                $entryCount++
            }
        }
    }
    if ($entryCount -ne 1) {
        Stop-Install "checksums.txt has $entryCount entries for $archiveName (expected exactly 1); aborting, nothing installed."
    }

    Write-Host 'Verifying SHA-256 checksum'
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $archivePath).Hash
    if ($actual -ine $expected) {
        Stop-Install "SHA-256 checksum mismatch for $archiveName (expected $expected, got $actual); aborting before extraction, nothing installed."
    }

    New-Item -ItemType Directory -Path $extractDir -Force | Out-Null
    Expand-Archive -LiteralPath $archivePath -DestinationPath $extractDir -Force

    $binarySource = Join-Path $extractDir $BinaryName
    if (-not (Test-Path -LiteralPath $binarySource -PathType Leaf)) {
        Stop-Install "archive $archiveName does not contain $BinaryName."
    }

    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    Copy-Item -LiteralPath $binarySource -Destination (Join-Path $installDir $BinaryName) -Force
    Write-Host "Installed redalert $VersionNum to $installDir\$BinaryName"

    # Add the install directory to the user PATH if it is missing. The raw value is read
    # without expanding %VARIABLES% so existing entries are preserved as they were stored.
    $envKey = 'HKCU:\Environment'
    $rawUserPath = (Get-Item -LiteralPath $envKey).GetValue(
        'Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $entries = @()
    if ($rawUserPath) {
        $entries = @($rawUserPath -split ';' | Where-Object { $_ -ne '' })
    }
    $normalizedInstallDir = $installDir.TrimEnd('\')
    $alreadyPresent = $false
    foreach ($entry in $entries) {
        if ($entry.TrimEnd('\') -ieq $normalizedInstallDir) {
            $alreadyPresent = $true
            break
        }
    }

    if ($alreadyPresent) {
        Write-Host "$installDir is already in your user PATH."
    }
    else {
        $newUserPath = (@($entries) + $installDir) -join ';'
        [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
        Write-Host "Added $installDir to your user PATH."
        Write-Host "Reopen your terminal to use 'redalert'."
    }
}
finally {
    if (Test-Path -LiteralPath $tmpDir) {
        Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
