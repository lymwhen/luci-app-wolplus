#Requires -Version 5.1
<#
.SYNOPSIS
  Builds root/usr/share/wolplus/wol-rdp-login (aarch64, static) with Docker.
.DESCRIPTION
  Produces the headless RDP login client that rapi/v1/session/create executes on the
  router. The binary is a build artefact (gitignored); build it before build_ipk.py,
  which refuses to package without it.
#>
param(
    [string]$Image = "messense/rust-musl-cross:aarch64-musl"
)

$ErrorActionPreference = "Stop"
$repo = Split-Path -Parent $PSScriptRoot
$build = Join-Path $repo "build"
New-Item -ItemType Directory -Force -Path $build | Out-Null

# Preflight: the whole cross toolchain lives inside the image, so a stopped Docker daemon is
# the most common failure and must be reported as such instead of a bare "exit 1".
docker info --format "{{.ServerVersion}}" 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) {
    throw "Docker daemon unreachable - start Docker Desktop, then retry"
}

Write-Host "==> cross build for aarch64-unknown-linux-musl via $Image"
docker run --rm --platform linux/amd64 `
    -v "${repo}:/repo" `
    -w /repo/wol-rdp `
    -e CARGO_TARGET_DIR=/repo/build/rdp-target `
    $Image sh /repo/wol-rdp/build.sh
if ($LASTEXITCODE -ne 0) { throw "cross build failed (exit $LASTEXITCODE)" }

$out = Join-Path $repo "root\usr\share\wolplus\wol-rdp-login"
$item = Get-Item $out
Write-Host ("==> OK: {0}  {1:N0} bytes" -f $out, $item.Length)