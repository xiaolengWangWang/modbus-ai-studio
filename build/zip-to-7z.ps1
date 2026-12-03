<#
.SYNOPSIS
  Produce and verify an optional 7z archive from an existing release ZIP.
.DESCRIPTION
  Requires Windows tar.exe (libarchive with 7zip and LZMA2 support). The original
  ZIP remains the automatic-update asset. Run only on trusted release ZIPs.
.EXAMPLE
  ./build/zip-to-7z.ps1 -ZipPath ./dist/v2.3.3/ModbusAIStudio-2.3.3-Windows-x64.zip
#>
param(
    [Parameter(Mandatory = $true)][string]$ZipPath,
    [string]$OutputPath
)
$ErrorActionPreference = 'Stop'
$zip = (Resolve-Path -LiteralPath $ZipPath).ProviderPath
if (-not $OutputPath) { $OutputPath = [IO.Path]::ChangeExtension($zip, '.7z') }
$out = [IO.Path]::GetFullPath($OutputPath)
if ($out -eq $zip -or (Test-Path -LiteralPath $out)) { throw 'Output must be a new file, distinct from the input ZIP.' }
if ([IO.Path]::GetExtension($out) -ne '.7z') { throw 'Output must have a .7z extension.' }
$tar = (Get-Command tar.exe -CommandType Application -ErrorAction Stop).Source
$temp = Join-Path ([IO.Path]::GetTempPath()) ('modbus-7z-' + [guid]::NewGuid().ToString('N'))
$source = Join-Path $temp 'source'
$verify = Join-Path $temp 'verify'
$candidate = Join-Path $temp 'candidate.7z'
try {
    New-Item -ItemType Directory -Path $source, $verify | Out-Null
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $source)
    $files = @(Get-ChildItem -LiteralPath $source -Recurse -File -Force)
    if ($files.Count -eq 0) { throw 'Input ZIP contains no files.' }
    & $tar -c --format 7zip --options '7zip:compression=lzma2,7zip:compression-level=9' -f $candidate -C $source .
    if ($LASTEXITCODE -ne 0) { throw '7z creation failed.' }
    & $tar -x -f $candidate -C $verify
    if ($LASTEXITCODE -ne 0) { throw '7z verification extraction failed.' }
    $actual = @(Get-ChildItem -LiteralPath $verify -Recurse -File -Force)
    if ($actual.Count -ne $files.Count) { throw 'File count differs after extraction.' }
    foreach ($file in $files) {
        $relative = $file.FullName.Substring($source.Length).TrimStart([char[]]'\/')
        $copy = Join-Path $verify $relative
        if (-not (Test-Path -LiteralPath $copy -PathType Leaf)) { throw "Missing file: $relative" }
        if ((Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $copy -Algorithm SHA256).Hash) { throw "Hash mismatch: $relative" }
    }
    [IO.File]::Copy($candidate, $out, $false)
    $zipBytes = (Get-Item -LiteralPath $zip).Length
    $outBytes = (Get-Item -LiteralPath $out).Length
    Write-Host "Verified $($files.Count) files with SHA-256. ZIP: $zipBytes bytes; 7z: $outBytes bytes."
    Get-FileHash -LiteralPath $out -Algorithm SHA256
} finally {
    if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp -Recurse -Force }
}
