# Installs Drizzle ERD from GitHub Releases, for you only. Nothing needs admin rights.
#   irm https://raw.githubusercontent.com/tigawanna/drizzle-toolbox/main/scripts/install.ps1 | iex
# To pick a version: & ([scriptblock]::Create((irm <that address>))) erd-v0.1.0
$ErrorActionPreference = 'Stop'

$repo = 'tigawanna/drizzle-toolbox'
$asset = 'drizzle-erd-windows-amd64.exe'
if (-not [Environment]::Is64BitOperatingSystem) { throw 'Only 64-bit Windows builds are published.' }

if ($args.Count -gt 0) {
  $tag = $args[0]
} else {
  # The repository can hold other tools, so only this one's finished releases count.
  # The brackets matter: without them Windows PowerShell pipes the whole list as one item.
  try {
    $tags = (Invoke-RestMethod "https://api.github.com/repos/$repo/releases?per_page=50") | ForEach-Object { $_.tag_name }
  } catch {
    # The API answers 403 after 60 requests an hour from one address, which a whole
    # network can share. The feed has no such limit, but lists only the newest few.
    $tags = (Invoke-RestMethod "https://github.com/$repo/releases.atom") | ForEach-Object { ($_.id -split '/')[-1] }
  }
  $tag = $tags | Where-Object { $_ -match '^erd-v[0-9.]+$' } | Select-Object -First 1
  if (-not $tag) { throw "There is no finished release yet. See https://github.com/$repo/releases" }
}
$base = "https://github.com/$repo/releases/download/$tag"

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("drizzle-erd-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  Write-Host "Downloading Drizzle ERD $($tag -replace '^erd-v')..."
  $file = Join-Path $tmp $asset
  $sums = Join-Path $tmp 'SHA256SUMS'
  Invoke-WebRequest "$base/$asset" -OutFile $file -UseBasicParsing
  Invoke-WebRequest "$base/SHA256SUMS" -OutFile $sums -UseBasicParsing
  $expected = Get-Content $sums | ForEach-Object { , ($_ -split '\s+') } |
    Where-Object { $_[1] -eq $asset } | ForEach-Object { $_[0] } | Select-Object -First 1
  if (-not $expected) { throw "$tag has no checksum for $asset." }
  if ((Get-FileHash $file -Algorithm SHA256).Hash -ne $expected) {
    throw 'The download does not match its checksum, so nothing was installed.'
  }

  $folder = Join-Path $env:LOCALAPPDATA 'Drizzle ERD'
  $target = Join-Path $folder 'drizzle-erd.exe'
  New-Item -ItemType Directory -Path $folder -Force | Out-Null
  Move-Item $file $target -Force # fails if the app is open: close it and run this again

  $shell = New-Object -ComObject WScript.Shell
  $link = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'Drizzle ERD.lnk'))
  $link.TargetPath = $target
  $link.Save()
  Write-Host "Installed $target. It is in the Start menu."
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
