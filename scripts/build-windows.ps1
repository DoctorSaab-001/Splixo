param(
    [string]$Version = "1.3.0"
)

$ErrorActionPreference = "Stop"

if ($Version -notmatch '^\d+\.\d+\.\d+([-.][0-9A-Za-z.]+)?$') {
    throw "Invalid release version: $Version"
}

$RepoRoot = Split-Path -Parent $PSScriptRoot
$PackageName = "Splixo-$Version-windows-x64"
$OutputDir = Join-Path $RepoRoot "dist\$PackageName"
$Zip = Join-Path $RepoRoot "dist\$PackageName.zip"
$InstallerOutputDir = Join-Path $RepoRoot "dist\installers"
$Installer = Join-Path $InstallerOutputDir "$PackageName-setup.exe"
$BuildTempDir = Join-Path $env:TEMP ("splixo-build-" + [guid]::NewGuid().ToString("N"))
$StageDir = Join-Path $BuildTempDir $PackageName
$InstallerTempDir = Join-Path $BuildTempDir "installers"
$ZipTemp = Join-Path $BuildTempDir "$PackageName.zip"
$ResourceOutput = Join-Path $RepoRoot "cmd\ethify-client\resource.syso"
$Icon = Join-Path $RepoRoot "assets\icon.ico"
$Manifest = Join-Path $RepoRoot "assets\Ethifi.manifest"
$WintunDll = Join-Path $RepoRoot "pkg\client\wintun_amd64.dll"
$Rsrc = Join-Path $env:USERPROFILE "go\bin\rsrc.exe"
$Iscc = Get-Command "ISCC.exe" -ErrorAction SilentlyContinue
if (-not $Iscc) {
    foreach ($candidate in @(
        (Join-Path $env:LOCALAPPDATA "Programs\Inno Setup 6\ISCC.exe"),
        (Join-Path ${env:ProgramFiles(x86)} "Inno Setup 6\ISCC.exe"),
        (Join-Path $env:ProgramFiles "Inno Setup 6\ISCC.exe")
    )) {
        if (Test-Path $candidate) {
            $Iscc = @{ Source = $candidate }
            break
        }
    }
}

if (-not (Test-Path $Rsrc)) {
    throw "Windows resource compiler not found. Run: go install github.com/akavel/rsrc@v0.10.2"
}
if (-not $Iscc) {
    throw "Inno Setup 6 compiler not found. Install Inno Setup 6 to build the Windows installer."
}
foreach ($required in @($Icon, $Manifest, $WintunDll)) {
    if (-not (Test-Path -LiteralPath $required -PathType Leaf)) {
        throw "Required release input not found: $required"
    }
}
foreach ($output in @($OutputDir, $Zip, $Installer, "$Zip.sha256", "$Installer.sha256")) {
    if (Test-Path -LiteralPath $output) {
        throw "Refusing to overwrite an existing release artifact: $output"
    }
}

New-Item -ItemType Directory -Path $BuildTempDir -Force | Out-Null
try {
    & $Rsrc "-arch" "amd64" "-ico" $Icon "-manifest" $Manifest "-o" $ResourceOutput
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to compile Windows resources."
    }

    Push-Location $RepoRoot
    $previousGoos = $env:GOOS
    $previousGoarch = $env:GOARCH
    $previousCgo = $env:CGO_ENABLED
    try {
        Push-Location (Join-Path $RepoRoot "ui_source")
        try {
            npm run typecheck
            if ($LASTEXITCODE -ne 0) {
                throw "Frontend type-check failed."
            }
            npm run build
            if ($LASTEXITCODE -ne 0) {
                throw "Frontend production build failed."
            }
        }
        finally {
            Pop-Location
        }

        New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
        New-Item -ItemType Directory -Path $InstallerTempDir -Force | Out-Null
        dotnet publish (Join-Path $RepoRoot "native\windows\Splixo.Windows.csproj") --configuration Release --runtime win-x64 --self-contained true --output (Join-Path $StageDir "native-ui")
        if ($LASTEXITCODE -ne 0) {
            throw "Native Windows UI publish failed."
        }
        Move-Item (Join-Path $StageDir "native-ui\Splixo.Windows.exe") (Join-Path $StageDir "Splixo.Windows.exe")
        Remove-Item -LiteralPath (Join-Path $StageDir "native-ui") -Recurse -Force

        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        $env:CGO_ENABLED = "0"
        go build -tags production -trimpath "-ldflags=-s -w -H=windowsgui -X main.version=$Version" -o (Join-Path $StageDir "Splixo.exe") ./cmd/ethify-client
        if ($LASTEXITCODE -ne 0) {
            throw "Splixo build failed."
        }
        go build -tags production -trimpath "-ldflags=-s -w -H=windowsgui -X main.version=$Version" -o (Join-Path $StageDir "EthifyNativeHost.exe") ./cmd/ethify-client
        if ($LASTEXITCODE -ne 0) {
            throw "Splixo Native Messaging host build failed."
        }

        Copy-Item (Join-Path $RepoRoot "README.md") (Join-Path $StageDir "README.txt")
        Copy-Item (Join-Path $RepoRoot "LICENSE") $StageDir
        Copy-Item $Icon $StageDir
        Copy-Item $WintunDll (Join-Path $StageDir "wintun.dll")
        Copy-Item (Join-Path $RepoRoot "configs") $StageDir -Recurse
        Copy-Item (Join-Path $RepoRoot "browser-extension") $StageDir -Recurse

        Compress-Archive -Path $StageDir -DestinationPath $ZipTemp
        & $Iscc.Source "/DAppVersion=$Version" "/DStageDir=$StageDir" "/O$InstallerTempDir" (Join-Path $RepoRoot "installer\Ethify.iss")
        if ($LASTEXITCODE -ne 0) {
            throw "Inno Setup installer build failed."
        }

        $installerTemp = Join-Path $InstallerTempDir (Split-Path -Leaf $Installer)
        if (-not (Test-Path -LiteralPath $installerTemp -PathType Leaf)) {
            throw "Inno Setup did not create the expected installer: $installerTemp"
        }
        $zipHash = (Get-FileHash -LiteralPath $ZipTemp -Algorithm SHA256).Hash
        $installerHash = (Get-FileHash -LiteralPath $installerTemp -Algorithm SHA256).Hash
        Set-Content -LiteralPath "$ZipTemp.sha256" -Value "$zipHash  $(Split-Path -Leaf $Zip)" -Encoding ascii
        Set-Content -LiteralPath "$installerTemp.sha256" -Value "$installerHash  $(Split-Path -Leaf $Installer)" -Encoding ascii

        New-Item -ItemType Directory -Path (Split-Path -Parent $OutputDir) -Force | Out-Null
        New-Item -ItemType Directory -Path $InstallerOutputDir -Force | Out-Null
        Move-Item -LiteralPath $StageDir -Destination $OutputDir
        Move-Item -LiteralPath $ZipTemp -Destination $Zip
        Move-Item -LiteralPath "$ZipTemp.sha256" -Destination "$Zip.sha256"
        Move-Item -LiteralPath $installerTemp -Destination $Installer
        Move-Item -LiteralPath "$installerTemp.sha256" -Destination "$Installer.sha256"
    }
    finally {
        if ($null -eq $previousGoos) { Remove-Item Env:\GOOS -ErrorAction SilentlyContinue } else { $env:GOOS = $previousGoos }
        if ($null -eq $previousGoarch) { Remove-Item Env:\GOARCH -ErrorAction SilentlyContinue } else { $env:GOARCH = $previousGoarch }
        if ($null -eq $previousCgo) { Remove-Item Env:\CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCgo }
        Pop-Location
    }
}
finally {
    Remove-Item -LiteralPath $BuildTempDir -Recurse -Force -ErrorAction SilentlyContinue
}

Write-Host "Built: $(Join-Path $OutputDir 'Splixo.exe')"
Write-Host "Portable package: $Zip"
Write-Host "Installer: $Installer"
Write-Host "ZIP SHA256: $zipHash"
Write-Host "Installer SHA256: $installerHash"
