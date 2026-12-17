$ErrorActionPreference = "Stop"

$Repo = "what1f/agyhub"
$InstallDir = if ($env:AGYHUB_INSTALL_DIR) { $env:AGYHUB_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "agyhub\bin" }
$BinPath = Join-Path $InstallDir "agyhub.exe"

$ArchRaw = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
switch ($ArchRaw) {
    "x64"   { $Arch = "amd64" }
    "amd64" { $Arch = "amd64" }
    "arm64" { $Arch = "arm64" }
    default { throw "Unsupported architecture: $ArchRaw" }
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

$Asset = "agyhub_windows_${Arch}.zip"
$Url = "https://github.com/${Repo}/releases/latest/download/${Asset}"
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("agyhub-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null

try {
    $ZipPath = Join-Path $TmpDir $Asset
    $Downloaded = $false
    try {
        Invoke-WebRequest -Uri $Url -OutFile $ZipPath -UseBasicParsing
        $Downloaded = $true
    } catch {
        $Downloaded = $false
    }

    if ($Downloaded -and (Test-Path $ZipPath)) {
        Expand-Archive -Path $ZipPath -DestinationPath $TmpDir -Force
        Copy-Item -Path (Join-Path $TmpDir "agyhub.exe") -Destination $BinPath -Force
    } elseif (Get-Command go -ErrorAction SilentlyContinue) {
        Write-Host "Building agyhub from source via go install..."
        $env:GOBIN = $InstallDir
        & go install "github.com/${Repo}/cmd/agyhub@latest"
        if ($LASTEXITCODE -ne 0) { throw "go install failed" }
    } else {
        throw "No prebuilt release found for windows/${Arch} and Go is not installed. Install Go (https://go.dev/dl/) or download from https://github.com/${Repo}/releases"
    }
} finally {
    Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue
}

# Add InstallDir to user PATH if not already present.
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
$PathEntries = if ($UserPath) { $UserPath -split ";" | Where-Object { $_ -ne "" } } else { @() }
if ($PathEntries -notcontains $InstallDir) {
    $NewUserPath = (@($PathEntries) + $InstallDir) -join ";"
    [Environment]::SetEnvironmentVariable("Path", $NewUserPath, "User")
    Write-Host "Added $InstallDir to User PATH."
}
if (($env:Path -split ";") -notcontains $InstallDir) {
    $env:Path = "$InstallDir;$env:Path"
}

Write-Host "Installed agyhub to $BinPath"
Write-Host "Run: agyhub up"
