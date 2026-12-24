[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$ReleaseDir
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = "Stop"
$root = [IO.Path]::GetFullPath((Resolve-Path -LiteralPath $ReleaseDir).Path)
$sumPath = Join-Path $root "SHA256SUMS.txt"
if (-not (Test-Path -LiteralPath $sumPath -PathType Leaf)) { throw "SHA256SUMS.txt is missing from $root" }
$sep = [IO.Path]::DirectorySeparatorChar
$expected = @{}
$lineNumber = 0
foreach ($line in [IO.File]::ReadAllLines($sumPath, [Text.Encoding]::UTF8)) {
    $lineNumber += 1
    if ([string]::IsNullOrWhiteSpace($line)) { continue }
    if ($line -notmatch "^([0-9a-fA-F]{64})  ([^/].*)$") { throw "Malformed SHA256SUMS line $lineNumber" }
    $hash = $matches[1].ToLowerInvariant()
    $rel = $matches[2].Replace("/", $sep)
    if ($expected.ContainsKey($rel)) { throw "Duplicate SHA256SUMS entry: $rel" }
    $full = [IO.Path]::GetFullPath((Join-Path $root $rel))
    if (-not $full.StartsWith($root.TrimEnd($sep) + $sep, [StringComparison]::OrdinalIgnoreCase)) { throw "SHA256SUMS path escapes release directory" }
    if (-not (Test-Path -LiteralPath $full -PathType Leaf)) { throw "Listed file is missing: $rel" }
    $actual = (Get-FileHash -LiteralPath $full -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $hash) { throw "SHA-256 mismatch: $rel" }
    $expected[$rel] = $true
}
$actualFiles = @(Get-ChildItem -LiteralPath $root -Recurse -File -Force | Where-Object { $_.FullName -ne $sumPath })
$unlisted = @($actualFiles | Where-Object { -not $expected.ContainsKey($_.FullName.Substring($root.Length + 1)) })
if ($unlisted.Count -gt 0) { throw ("Files missing from SHA256SUMS.txt: " + (($unlisted | ForEach-Object Name) -join ", ")) }
Write-Host ("SHA256SUMS verified: " + $expected.Count + " files in " + $root)
