param(
    [Parameter(Mandatory = $false)]
    [string]$Version = "1.0.0",

    [Parameter(Mandatory = $false)]
    [string]$Repo = "ryu982/kakaotalk-multi",

    [switch]$SkipInstaller
)

$ErrorActionPreference = "Stop"

$cleanVersion = $Version.TrimStart("v")
if ($cleanVersion -notmatch '^\d+\.\d+\.\d+$') {
    throw "Version must be semantic version X.Y.Z (got: $Version)"
}

$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    $distDir = Join-Path $root "dist"
    New-Item -ItemType Directory -Force -Path $distDir | Out-Null

    # 1. Generate Windows resource (.syso: app icon, manifest, Korean/English version info)
    $winres = Get-Command "go-winres" -ErrorAction SilentlyContinue
    if (-not $winres) {
        $gopathBin = Join-Path (go env GOPATH) "bin\go-winres.exe"
        if (Test-Path $gopathBin) {
            $winres = Get-Command $gopathBin
        }
    }
    if (-not $winres) {
        Write-Host "Installing go-winres..."
        go install github.com/tc-hib/go-winres@latest
        if ($LASTEXITCODE -ne 0) { throw "Failed to install go-winres" }
        $gopathBin = Join-Path (go env GOPATH) "bin\go-winres.exe"
        $winres = Get-Command $gopathBin
    }

    Write-Host "[1/4] Generating Windows resources (v$cleanVersion)..."
    & $winres.Source make --arch amd64 --product-version $cleanVersion --file-version $cleanVersion
    if ($LASTEXITCODE -ne 0) { throw "go-winres make failed" }

    # 2. Build KakaoTalkMulti.exe
    $exePath = Join-Path $distDir "KakaoTalkMulti.exe"
    Write-Host "[2/4] Building KakaoTalkMulti.exe (v$cleanVersion)..."
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $ldflags = "-s -w -H windowsgui -X main.appVersion=$cleanVersion -X main.updateManifestURL=https://github.com/$Repo/releases/latest/download/update.json"
    go build -trimpath -ldflags $ldflags -o $exePath .
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }

    $exeHash = (Get-FileHash -Algorithm SHA256 -Path $exePath).Hash.ToLowerInvariant()

    # 3. Build Inno Setup installer
    $installerPath = Join-Path $distDir "KakaoTalkMultiSetup.exe"
    $installerHash = ""
    if (-not $SkipInstaller) {
        $iscc = $null
        $candidates = @(
            (Get-Command "ISCC.exe" -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source -ErrorAction SilentlyContinue),
            (Join-Path $env:LOCALAPPDATA "Programs\Inno Setup 6\ISCC.exe"),
            "C:\Program Files (x86)\Inno Setup 6\ISCC.exe",
            "C:\Program Files\Inno Setup 6\ISCC.exe"
        )
        foreach ($c in $candidates) {
            if ($c -and (Test-Path $c)) {
                $iscc = $c
                break
            }
        }
        if (-not $iscc) {
            throw "Inno Setup 6 (ISCC.exe) not found. Install via: winget install --id JRSoftware.InnoSetup --scope user"
        }

        Write-Host "[3/4] Building installer KakaoTalkMultiSetup.exe (v$cleanVersion)..."
        $issPath = Join-Path $root "installer\setup.iss"
        & $iscc "/DAppVersion=$cleanVersion" $issPath
        if ($LASTEXITCODE -ne 0) { throw "ISCC.exe failed" }

        $installerHash = (Get-FileHash -Algorithm SHA256 -Path $installerPath).Hash.ToLowerInvariant()
    } else {
        Write-Host "[3/4] Skipping installer build (-SkipInstaller)."
    }

    # 4. Generate submarine-patch manifest (update.json) and SHA256SUMS.txt
    Write-Host "[4/4] Generating update.json and SHA256SUMS.txt..."
    $tag = "v$cleanVersion"
    $manifest = [ordered]@{
        version          = $cleanVersion
        exe_url          = "https://github.com/$Repo/releases/download/$tag/KakaoTalkMulti.exe"
        sha256           = $exeHash
        published_at     = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    }
    if ($installerHash) {
        $manifest["installer_url"] = "https://github.com/$Repo/releases/download/$tag/KakaoTalkMultiSetup.exe"
        $manifest["installer_sha256"] = $installerHash
    }

    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    $manifestJson = ($manifest | ConvertTo-Json -Depth 4) + "`n"
    [System.IO.File]::WriteAllText((Join-Path $distDir "update.json"), $manifestJson, $utf8NoBom)

    $sums = @("$exeHash  KakaoTalkMulti.exe")
    if ($installerHash) {
        $sums += "$installerHash  KakaoTalkMultiSetup.exe"
    }
    [System.IO.File]::WriteAllText((Join-Path $distDir "SHA256SUMS.txt"), ($sums -join "`n") + "`n", $utf8NoBom)

    Write-Host ""
    Write-Host "Build completed for v$cleanVersion"
    Write-Host "  Executable : $exePath ($((Get-Item $exePath).Length) bytes, sha256=$exeHash)"
    if ($installerHash) {
        Write-Host "  Installer  : $installerPath ($((Get-Item $installerPath).Length) bytes, sha256=$installerHash)"
    }
    Write-Host "  Manifest   : $(Join-Path $distDir 'update.json')"
}
finally {
    Pop-Location
}
