#Requires -Version 5.1
<#
.SYNOPSIS
  Builds root/usr/share/wolplus/wol-rdp-login from wol-rdp-go (pure-Go cross build).
.DESCRIPTION
  Alternative to build_rdp_login.ps1 (Rust edition). No Docker needed: grdp is pure Go,
  so CGO_ENABLED=0 cross-compiles for every GOARCH, including mips/mipsle which the
  Rust+ring edition cannot target. Produces the same artifact path; rapi is agnostic.
.PARAMETER Arch
  GOARCH value, e.g. arm64 (jdcloud/qualcommax, cudy, cmcc), mipsle (ramips),
  arm, 386, amd64.
#>
param(
    [string]$Arch = "arm64",
    [string]$GoExe = ""
)

$ErrorActionPreference = "Stop"
$repo = Split-Path -Parent $PSScriptRoot
function Test-Go([string]$exe) {
    if (-not $exe) { return $false }
    if (-not (Get-Command $exe -ErrorAction SilentlyContinue)) { return $false }
    # vsm shims print to stderr and return nonzero; run through cmd so that
    # ErrorActionPreference=Stop never sees a NativeCommandError.
    cmd /c "`"$exe`" version >NUL 2>&1" | Out-Null
    return ($LASTEXITCODE -eq 0)
}
if (-not $GoExe) {
    # vsm shims masquerade as go but refuse the toolchain unless vsm-install'd,
    # so actually probe each candidate instead of trusting PATH order.
    foreach ($cand in @((Get-Command go -ErrorAction SilentlyContinue).Source,
                        "C:\Program Files\Go\bin\go.exe",
                        "$env:LOCALAPPDATA\Programs\Go\bin\go.exe",
                        "/usr/local/go/bin/go", "go")) {
        if (Test-Go $cand) { $GoExe = $cand; break }
    }
    if (-not $GoExe) { throw "go not found - install Go 1.23+ or pass -GoExe" }
}

$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
$env:GOARCH = $Arch

$buildDir = Join-Path $repo "build"
New-Item -ItemType Directory -Force -Path $buildDir | Out-Null
$out = Join-Path $buildDir "wol-rdp-login-linux-$Arch"

Push-Location (Join-Path $repo "wol-rdp-go")
try {
    Write-Host "==> go build linux/$Arch via $GoExe"
    & $GoExe build -trimpath -ldflags "-s -w" -o $out .
    if ($LASTEXITCODE -ne 0) { throw "cross build failed (exit $LASTEXITCODE)" }
}
finally { Pop-Location }

$dstDir = Join-Path $repo "root\usr\share\wolplus"
New-Item -ItemType Directory -Force -Path $dstDir | Out-Null
Copy-Item $out (Join-Path $dstDir "wol-rdp-login") -Force
$item = Get-Item (Join-Path $dstDir "wol-rdp-login")
Write-Host ("==> OK: {0}  {1:N0} bytes" -f $item.FullName, $item.Length)
