#Requires -Version 5.1
<#
.SYNOPSIS
  Build TamuMux Windows amd64 binaries, portable zip, optional Inno Setup installer, and SHA256SUMS.
.PARAMETER Version
  Semantic version stamped into binaries and artifact names.
.PARAMETER SkipInstaller
  Skip Inno Setup compilation even if ISCC is available.
#>
[CmdletBinding()]
param(
    [string]$Version = "2.0.0-dev",
    [string]$Channel = "dev",
    [string]$UpdateRepo = "",
    [string]$UpdatePublicKeyHex = "",
    [string]$PackageManager = "standalone",
    [switch]$SkipInstaller
)

$ErrorActionPreference = "Stop"
$Root = Resolve-Path (Join-Path $PSScriptRoot "..\..")
Set-Location $Root

$goBin = Join-Path $env:LOCALAPPDATA "Programs\go\bin"
$userGo = Join-Path $env:USERPROFILE "go\bin"
$env:PATH = "$goBin;$userGo;$env:PATH"

function Find-ISCC {
    $candidates = @(
        "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
        "${env:ProgramFiles}\Inno Setup 6\ISCC.exe",
        "${env:ProgramFiles(x86)}\Inno Setup 7\ISCC.exe",
        "${env:ProgramFiles}\Inno Setup 7\ISCC.exe",
        "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe"
    )
    foreach ($c in $candidates) {
        if ($c -and (Test-Path $c)) { return $c }
    }
    $cmd = Get-Command iscc -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    return $null
}

function Get-GitCommit {
    try { return (git rev-parse --short HEAD).Trim() } catch { return "local" }
}

$commit = Get-GitCommit
$buildDate = [DateTime]::UtcNow.ToString("yyyy-MM-ddTHH:mm:ssZ")
$dist = Join-Path $Root "dist\windows-amd64"
$outDir = Join-Path $Root "dist"
New-Item -ItemType Directory -Force -Path $dist, $outDir | Out-Null

$ldflags = @(
    "-s", "-w",
    "-X github.com/jeelo-byte/tamumux/internal/version.Version=$Version",
    "-X github.com/jeelo-byte/tamumux/internal/version.Commit=$commit",
    "-X github.com/jeelo-byte/tamumux/internal/version.BuildDate=$buildDate",
    "-X github.com/jeelo-byte/tamumux/internal/version.Channel=$Channel",
    "-X github.com/jeelo-byte/tamumux/internal/version.PackageManager=$PackageManager"
) -join " "
if ($UpdateRepo) {
    $ldflags += " -X github.com/jeelo-byte/tamumux/internal/version.UpdateRepo=$UpdateRepo"
}
if ($UpdatePublicKeyHex) {
    if ($UpdatePublicKeyHex.Length -ne 64) { throw "UpdatePublicKeyHex must be 64 hex characters" }
    $ldflags += " -X github.com/jeelo-byte/tamumux/internal/version.UpdatePublicKeyHex=$UpdatePublicKeyHex"
}

Write-Host "Building Windows amd64 binaries ($Version)..."
# Portable ZIP keeps the console subsystem so interactive `tamumuxd.exe -version`
# prints in PowerShell. Desktop/CLI start the daemon with CREATE_NO_WINDOW, so
# users do not see an extra console. Inno Setup rebuilds tamumuxd.exe with
# -H=windowsgui below so HKCU Run login autostart never flashes a window.
$targets = [ordered]@{
    "tamumuxd.exe"         = @{ Pkg = "./cmd/tamumuxd"; ExtraLd = ""; Tags = "" }
    "tamumux.exe"          = @{ Pkg = "./cmd/tamumux"; ExtraLd = ""; Tags = "" }
    "tamumux-desktop.exe"  = @{ Pkg = "./desktop"; ExtraLd = "-H=windowsgui"; Tags = "desktop,production" }
    "tamumux-updater.exe"  = @{ Pkg = "./cmd/tamumux-updater"; ExtraLd = ""; Tags = "" }
}
foreach ($name in $targets.Keys) {
    $pkg = $targets[$name].Pkg
    $extra = $targets[$name].ExtraLd
    $tags = $targets[$name].Tags
    if (-not (Test-Path (Join-Path $Root ($pkg -replace '^\./', '')))) {
        throw "missing required package $pkg"
    }
    $binLd = if ($extra) { "$extra $ldflags" } else { $ldflags }
    if ($tags) {
        & go build -trimpath -tags $tags -ldflags $binLd -o (Join-Path $dist $name) $pkg
    } else {
        & go build -trimpath -ldflags $binLd -o (Join-Path $dist $name) $pkg
    }
    if ($LASTEXITCODE -ne 0) { throw "go build $pkg failed" }
}

$pluginSrc = Join-Path $Root "plugins\opencode-tamumux"
$pluginDst = Join-Path $dist "plugins\opencode-tamumux"
if (Test-Path $pluginSrc) {
    New-Item -ItemType Directory -Force -Path $pluginDst | Out-Null
    Copy-Item -Recurse -Force (Join-Path $pluginSrc "*") $pluginDst
}

# Zip the portable console-subsystem tamumuxd.exe before the Inno GUI rebuild.
$zipName = "TamuMux-$Version-windows-amd64-portable.zip"
$zipPath = Join-Path $outDir $zipName
if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
Compress-Archive -Path (Join-Path $dist "*") -DestinationPath $zipPath -Force
Write-Host "Wrote $zipPath"

$setupPath = $null
if (-not $SkipInstaller) {
    $iscc = Find-ISCC
    if (-not $iscc) {
        Write-Warning "Inno Setup ISCC.exe not found. Portable zip was built; install Inno Setup 6/7 to produce the setup EXE."
    } else {
        $iss = Join-Path $Root "packaging\windows\tamumux.iss"
        $numericVer = ($Version -replace '-.*$', '') + ".0"
        # GUI subsystem: installed login autostart must not flash a console window.
        $innoPmLd = "-H=windowsgui " + ($ldflags -replace "PackageManager=$PackageManager", "PackageManager=inno")
        & go build -trimpath -ldflags $innoPmLd -o (Join-Path $dist "tamumuxd.exe") "./cmd/tamumuxd"
        if ($LASTEXITCODE -ne 0) { throw "go build inno tamumuxd failed" }
        & $iscc "/DMyAppVersion=$Version" "/DMyAppNumericVersion=$numericVer" "/DDistDir=$dist" "/DOutputDir=$outDir" $iss
        if ($LASTEXITCODE -ne 0) { throw "ISCC failed" }
        $setupPath = Join-Path $outDir "TamuMux-Setup-$Version-windows-amd64.exe"
        Write-Host "Wrote $setupPath"
    }
}

$sums = Join-Path $outDir "SHA256SUMS-windows.txt"
$files = @($zipPath)
if ($setupPath -and (Test-Path $setupPath)) { $files += $setupPath }
$lines = foreach ($f in $files) {
    $hash = (Get-FileHash -Algorithm SHA256 $f).Hash.ToLowerInvariant()
    "{0}  {1}" -f $hash, (Split-Path $f -Leaf)
}
Set-Content -Path $sums -Value $lines -Encoding ascii
Write-Host "Wrote $sums"
Write-Host "Windows build complete."
