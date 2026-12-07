# Downloads the pinned Windows x86_64 mpv Sidecar binary for Tauri bundling.
# Never commit the downloaded .exe to Git.
param(
    [string]$OutDir = (Join-Path $PSScriptRoot "..\binaries")
)

$ErrorActionPreference = "Stop"
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$TargetExe = Join-Path $OutDir "mpv-x86_64-pc-windows-msvc.exe"
if (Test-Path $TargetExe) {
    Write-Host "mpv Sidecar already exists at $TargetExe"
    exit 0
}

Write-Host "Fetching latest shinchiro/mpv-winbuild-cmake release metadata..."
$release = Invoke-RestMethod -Uri "https://api.github.com/repos/shinchiro/mpv-winbuild-cmake/releases/latest" -Headers @{ "User-Agent" = "MoonCastDesktopBuild" }
$asset = $release.assets | Where-Object { $_.name -match '^mpv-x86_64-\d{8}-git-.*\.7z$' -and $_.name -notmatch 'v3' } | Select-Object -First 1
if (-not $asset) {
    throw "Could not find mpv-x86_64 .7z asset in latest release"
}

$tmpDir = Join-Path $env:TEMP ("mooncast-mpv-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $tmpDir | Out-Null
$archive = Join-Path $tmpDir $asset.name

Write-Host "Downloading $($asset.name)..."
Invoke-WebRequest -Uri $asset.browser_download_url -OutFile $archive

$sevenZip = (Get-Command 7z -ErrorAction SilentlyContinue).Source
if (-not $sevenZip) {
    $default7z = "C:\Program Files\7-Zip\7z.exe"
    if (Test-Path $default7z) { $sevenZip = $default7z }
}
if (-not $sevenZip) {
    throw "7z.exe is required to extract $($asset.name)"
}

& $sevenZip x $archive "-o$tmpDir\extracted" -y | Out-Null
$mpvExe = Get-ChildItem -Path "$tmpDir\extracted" -Recurse -Filter "mpv.exe" | Select-Object -First 1
if (-not $mpvExe) {
    throw "mpv.exe not found inside archive"
}

Copy-Item -Force $mpvExe.FullName $TargetExe
$sha = (Get-FileHash -Algorithm SHA256 $TargetExe).Hash.ToLower()
Write-Host "Prepared $TargetExe (SHA-256: $sha)"
Remove-Item -Recurse -Force $tmpDir
