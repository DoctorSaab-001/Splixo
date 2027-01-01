param(
  [string]$Source = (Join-Path $PSScriptRoot "..\browser-extension"),
  [string]$Destination = (Join-Path $PSScriptRoot "..\bin\browser-extension")
)

$ErrorActionPreference = "Stop"
$Source = (Resolve-Path -LiteralPath $Source).Path
if (-not (Test-Path -LiteralPath $Destination)) {
  New-Item -ItemType Directory -Path $Destination | Out-Null
}

Get-ChildItem -LiteralPath $Source -File | ForEach-Object {
  Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $Destination $_.Name) -Force
}

$sourceFiles = Get-ChildItem -LiteralPath $Source -File
$destinationFiles = Get-ChildItem -LiteralPath $Destination -File
$mismatches = @()

foreach ($file in $sourceFiles) {
  $destinationPath = Join-Path $Destination $file.Name
  if (-not (Test-Path -LiteralPath $destinationPath)) {
    $mismatches += "$($file.Name) missing from destination"
    continue
  }
  $sourceHash = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash
  $destinationHash = (Get-FileHash -LiteralPath $destinationPath -Algorithm SHA256).Hash
  if ($sourceHash -ne $destinationHash) {
    $mismatches += "$($file.Name) SHA-256 mismatch"
  }
  Write-Output "$($file.Name)  $sourceHash"
}

if ($mismatches.Count -gt 0) {
  Write-Output ($mismatches -join "`n")
  exit 1
}

foreach ($file in $sourceFiles) {
  if ($file.Extension -eq ".js") {
    node --check $file.FullName
  }
}

Write-Output "Browser extension sync OK: $($sourceFiles.Count) files matched, JS syntax valid."