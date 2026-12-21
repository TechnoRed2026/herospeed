# irm https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.ps1 | iex
# Env: HEROSPEED_TAG=vX.Y.Z  HEROSPEED_BIN=C:\path\herospeed.exe
function Install-HeroSpeed {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  $repo = 'TechnoRed2026/herospeed'
  $target = if ($env:HEROSPEED_BIN) { $env:HEROSPEED_BIN } else { Join-Path $env:LOCALAPPDATA 'Programs\HeroSpeed\herospeed.exe' }
  $tag = $env:HEROSPEED_TAG
  if ($tag -and $tag -cnotmatch '^v[0-9]+\.[0-9]+\.[0-9]+$') { throw 'Expected HEROSPEED_TAG=vX.Y.Z' }
  if (Test-Path -LiteralPath $target -PathType Leaf) {
    if ($tag) { & $target update --tag $tag } else { & $target update }
    if ($LASTEXITCODE) { throw 'HeroSpeed update failed.' }
    return
  }
  $fromSource = {
    $go = Get-Command go.exe -ErrorAction SilentlyContinue
    if (!$go) { throw 'No release yet and Go is not installed. Install Go from https://go.dev/dl, then run this command again.' }
    Write-Host '  [*] No prebuilt release yet; building from source...' -ForegroundColor Magenta
    $dir = Split-Path -Parent $target
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $ref = if ($tag) { $tag } else { 'main' }
    $env:GOBIN = $dir; $env:CGO_ENABLED = '0'; $env:GOTOOLCHAIN = 'auto'
    & go.exe install "github.com/TechnoRed2026/herospeed/cmd/herospeed@$ref"
    if ($LASTEXITCODE) { throw 'Build failed.' }
    Write-Host "  [*] Installed $target (add $dir to your PATH if needed)" -ForegroundColor Magenta
  }
  $cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  if ($cpu -notin 'AMD64', 'ARM64') { throw 'No prebuilt release for this CPU. With Go: go install github.com/TechnoRed2026/herospeed/cmd/herospeed@latest' }
  $asset = "herospeed_windows_$($cpu.ToLowerInvariant()).zip"
  $base = "https://github.com/$repo/releases"
  $base = if ($tag) { "$base/download/$tag" } else { "$base/latest/download" }
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    Write-Host "  [*] Downloading $asset and verifying SHA-256..." -ForegroundColor Magenta
    $sums = Join-Path $tmp 'checksums.txt'
    $zip = Join-Path $tmp $asset
    try { Invoke-WebRequest -UseBasicParsing -TimeoutSec 30 -Uri "$base/checksums.txt" -OutFile $sums }
    catch { & $fromSource; return }
    $pattern = '^([0-9a-f]{64})\s+' + [regex]::Escape($asset) + '$'
    $lines = @(Get-Content -LiteralPath $sums | Where-Object { $_ -match $pattern })
    if ($lines.Count -ne 1 -or $lines[0] -notmatch $pattern) { throw 'Missing or invalid checksum.' }
    $expected = $Matches[1]
    Invoke-WebRequest -UseBasicParsing -TimeoutSec 300 -Uri "$base/$asset" -OutFile $zip
    if ((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant() -ne $expected) { throw 'SHA-256 mismatch; refusing to install.' }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $archive = [IO.Compression.ZipFile]::OpenRead($zip)
    $exe = Join-Path $tmp 'herospeed.exe'
    try {
      $entry = $archive.GetEntry('herospeed.exe')
      if (!$entry -or $entry.Length -gt 256MB) { throw 'Invalid release archive.' }
      [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $exe)
    } finally { $archive.Dispose() }
    & $exe version | Out-Null
    if ($LASTEXITCODE) { throw 'The downloaded binary does not run on this system.' }
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $target) | Out-Null
    Move-Item -LiteralPath $exe -Destination $target -Force
    $dir = Split-Path -Parent $target
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (($userPath -split ';') -notcontains $dir) {
      [Environment]::SetEnvironmentVariable('Path', (($userPath, $dir) -ne '' -join ';'), 'User')
      Write-Host "  [*] Added $dir to your user PATH. Open a new terminal, then run: herospeed" -ForegroundColor Magenta
    }
    Write-Host "  [*] Installed $target" -ForegroundColor Magenta
  } finally { Remove-Item -LiteralPath $tmp -Recurse -Force }
}
Install-HeroSpeed
