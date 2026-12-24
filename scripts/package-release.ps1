[CmdletBinding()]
param(
    [ValidatePattern("^[A-Za-z0-9][A-Za-z0-9._-]{0,40}$")]
    [string]$Version = "v0.2.0-preview.1",
    [string]$GoExe = "go",
    [switch]$Force,
    [switch]$SkipBuild
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = "Stop"

$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot ".."))
$releaseRoot = [IO.Path]::GetFullPath((Join-Path $repo "release"))
$outDir = [IO.Path]::GetFullPath((Join-Path $releaseRoot $Version))
$sep = [IO.Path]::DirectorySeparatorChar
if (-not $outDir.StartsWith($releaseRoot.TrimEnd($sep) + $sep, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Release output path escaped the release directory"
}
if ($Version -notmatch "^[A-Za-z0-9][A-Za-z0-9._-]{0,40}$") { throw "Version is not a safe release label" }
if (Test-Path -LiteralPath $outDir) {
    if (-not $Force) { throw "Release directory already exists: $outDir (rerun with -Force to replace it)" }
    Remove-Item -LiteralPath $outDir -Recurse -Force
}
New-Item -ItemType Directory -Path $releaseRoot -Force | Out-Null
$stage = [IO.Path]::GetFullPath((Join-Path $releaseRoot (".stage-" + [Guid]::NewGuid().ToString("N"))))
if (-not $stage.StartsWith($releaseRoot.TrimEnd($sep) + $sep, [StringComparison]::OrdinalIgnoreCase)) { throw "Staging path escaped release root" }
New-Item -ItemType Directory -Path $stage -Force | Out-Null
$work = [IO.Path]::GetFullPath((Join-Path ([IO.Path]::GetTempPath()) ("vapra-release-work-" + [Guid]::NewGuid().ToString("N"))))
New-Item -ItemType Directory -Path $work -Force | Out-Null
$utf8 = New-Object System.Text.UTF8Encoding($false)

function Write-Utf8([string]$Path, [string]$Text) {
    [IO.File]::WriteAllText($Path, $Text, $utf8)
}
function Copy-IntoStage([string]$Relative) {
    $src = Join-Path $repo $Relative
    if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "Required release input missing: $Relative" }
    $dst = Join-Path $stage $Relative
    New-Item -ItemType Directory -Path (Split-Path $dst -Parent) -Force | Out-Null
    Copy-Item -LiteralPath $src -Destination $dst -Force
}

$exe = Join-Path $repo "dist\vapralan.exe"
if (-not $SkipBuild) {
    $goCommand = Get-Command -Name $GoExe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $goCommand) { throw "Go compiler not found: $GoExe. Pass -GoExe <path> or add Go 1.25+ to PATH." }
    $goPath = $goCommand.Source
    $oldCgo, $oldGoos, $oldGoarch = $env:CGO_ENABLED, $env:GOOS, $env:GOARCH
    Push-Location $repo
    try {
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        New-Item -ItemType Directory -Path (Join-Path $repo "dist") -Force | Out-Null
        & $goPath build -trimpath -buildvcs=false -o $exe ./cmd/vapralan
        if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
        $buildInfo = (& $goPath version -m $exe | Out-String)
        if ($buildInfo -notmatch "CGO_ENABLED=0") { throw "Built exe does not report CGO_ENABLED=0" }
    } finally {
        if ($null -eq $oldCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $oldCgo }
        if ($null -eq $oldGoos) { Remove-Item Env:GOOS -ErrorAction SilentlyContinue } else { $env:GOOS = $oldGoos }
        if ($null -eq $oldGoarch) { Remove-Item Env:GOARCH -ErrorAction SilentlyContinue } else { $env:GOARCH = $oldGoarch }
        Pop-Location
    }
}
if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw "vapralan.exe is missing; omit -SkipBuild to build it" }
Copy-Item -LiteralPath $exe -Destination (Join-Path $stage "vapralan.exe") -Force
$exeHash = (Get-FileHash -LiteralPath (Join-Path $stage "vapralan.exe") -Algorithm SHA256).Hash.ToLowerInvariant()
$exeBytes = (Get-Item -LiteralPath (Join-Path $stage "vapralan.exe")).Length

$apkSource = Join-Path $repo "dist\VapraReceiver-debug.apk"
$apkNote = "not present in this package"
$apkHash = "not-included"
$apkBytes = 0
if (Test-Path -LiteralPath $apkSource -PathType Leaf) {
    Copy-Item -LiteralPath $apkSource -Destination (Join-Path $stage "VapraReceiver-debug.apk") -Force
    $apkHash = (Get-FileHash -LiteralPath (Join-Path $stage "VapraReceiver-debug.apk") -Algorithm SHA256).Hash.ToLowerInvariant()
    $apkBytes = (Get-Item -LiteralPath (Join-Path $stage "VapraReceiver-debug.apk")).Length
    $apkNote = "Android debug APK included"
}

# The iOS deliverable is source only. Never synthesize an IPA or claim a signed build.
$iosSource = Join-Path $repo "ios"
if (-not (Test-Path -LiteralPath $iosSource -PathType Container)) { throw "ios source directory missing" }
$iosWork = Join-Path $work "ios"
Copy-Item -LiteralPath $iosSource -Destination $iosWork -Recurse -Force
Get-ChildItem -LiteralPath $iosWork -Recurse -Directory -Force | Where-Object { $_.Name -in @("DerivedData", "xcuserdata", ".build", ".swiftpm", "build") } | Sort-Object { $_.FullName.Length } -Descending | Remove-Item -Recurse -Force
Get-ChildItem -LiteralPath $iosWork -Recurse -File -Force | Where-Object { $_.Name -like "*.xcuserstate" -or $_.Name -eq ".DS_Store" } | Remove-Item -Force
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.IO.Compression
$iosZip = Join-Path $stage "VapraReceiver-ios-source.zip"
$iosZipStream = [IO.File]::Open($iosZip, [IO.FileMode]::Create)
try {
    $iosArchive = New-Object IO.Compression.ZipArchive -ArgumentList $iosZipStream, ([IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($file in (Get-ChildItem -LiteralPath $iosWork -Recurse -File -Force | Sort-Object FullName)) {
            $rel = $file.FullName.Substring($iosWork.Length + 1).Replace("\", "/")
            [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile($iosArchive, $file.FullName, "ios/" + $rel, [IO.Compression.CompressionLevel]::Optimal)
        }
    } finally { $iosArchive.Dispose() }
} finally { $iosZipStream.Dispose() }
$zipCheck = [IO.Compression.ZipFile]::OpenRead($iosZip)
try {
    $zipNames = @($zipCheck.Entries | ForEach-Object { $_.FullName.Replace("\", "/") })
    if (-not ($zipNames -contains "ios/VapraReceiver.xcodeproj/project.pbxproj")) { throw "iOS source archive has no Xcode project" }
    if ($zipNames.Count -lt 20) { throw "iOS source archive unexpectedly small" }
} finally { $zipCheck.Dispose() }
$iosHash = (Get-FileHash -LiteralPath $iosZip -Algorithm SHA256).Hash.ToLowerInvariant()
$iosBytes = (Get-Item -LiteralPath $iosZip).Length

Copy-IntoStage "README.md"
Copy-IntoStage "SECURITY.md"
$docsSource = Join-Path $repo "docs"
if (Test-Path -LiteralPath $docsSource -PathType Container) {
    $docsDest = Join-Path $stage "docs"
    New-Item -ItemType Directory -Path $docsDest -Force | Out-Null
    Copy-Item -Path (Join-Path $docsSource "*") -Destination $docsDest -Recurse -Force
}
$license = Join-Path $repo "LICENSE"
if (Test-Path -LiteralPath $license -PathType Leaf) { Copy-Item -LiteralPath $license -Destination (Join-Path $stage "LICENSE") -Force }

$acceptance = $null
$accPath = Join-Path $repo "docs\acceptance-results.json"
if (Test-Path -LiteralPath $accPath) { $acceptance = Get-Content -LiteralPath $accPath -Raw -Encoding UTF8 | ConvertFrom-Json }
if ($null -eq $acceptance) { throw "docs/acceptance-results.json is required before packaging" }
$passCount = @($acceptance.checks | Where-Object status -eq "PASS").Count
$failCount = @($acceptance.checks | Where-Object status -eq "FAIL").Count
$skipCount = @($acceptance.checks | Where-Object status -eq "SKIP").Count
$unverifiedCount = @($acceptance.unverified).Count
if ($acceptance.binarySha256 -ne $exeHash) {
    throw "docs/acceptance-results.json was generated for a different exe; rebuild/re-run acceptance before packaging"
}
if ($failCount -gt 0) { throw "docs/acceptance-results.json contains FAIL checks; refusing to package" }

$templatePath = Join-Path $PSScriptRoot "release-notes-template.md"
if (-not (Test-Path -LiteralPath $templatePath)) { throw "Release notes template is missing" }
$notes = [IO.File]::ReadAllText($templatePath, $utf8)
$now = [DateTimeOffset]::Now.ToString("yyyy-MM-dd HH:mm zzz")
$replacements = @{
    "{{VERSION}}" = $Version
    "{{DATE}}" = $now
    "{{EXE_SHA256}}" = $exeHash
    "{{EXE_BYTES}}" = [string]$exeBytes
    "{{APK_SHA256}}" = $apkHash
    "{{APK_BYTES}}" = [string]$apkBytes
    "{{APK_STATUS}}" = $apkNote
    "{{IOS_ZIP_SHA256}}" = $iosHash
    "{{IOS_ZIP_BYTES}}" = [string]$iosBytes
    "{{PASS_COUNT}}" = [string]$passCount
    "{{FAIL_COUNT}}" = [string]$failCount
    "{{SKIP_COUNT}}" = [string]$skipCount
    "{{UNVERIFIED_COUNT}}" = [string]$unverifiedCount
}
foreach ($key in $replacements.Keys) { $notes = $notes.Replace($key, $replacements[$key]) }
if ($notes -match "\{\{[^}]+\}\}") { throw "Unreplaced placeholder remains in RELEASE_NOTES.md" }
$notesPath = Join-Path $stage "RELEASE_NOTES.md"
Write-Utf8 $notesPath $notes
Write-Utf8 (Join-Path $repo "RELEASE_NOTES.md") $notes

$sumFile = Join-Path $stage "SHA256SUMS.txt"
$sumLines = Get-ChildItem -LiteralPath $stage -Recurse -File -Force | Where-Object { $_.FullName -ne $sumFile } | Sort-Object FullName | ForEach-Object {
    $relative = $_.FullName.Substring($stage.Length + 1).Replace("\", "/")
    $hash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    "$hash  $relative"
}
[IO.File]::WriteAllLines($sumFile, [string[]]$sumLines, $utf8)

Move-Item -LiteralPath $stage -Destination $outDir
$stage = ""

$verify = Join-Path $PSScriptRoot "verify-release.ps1"
if (Test-Path -LiteralPath $verify -PathType Leaf) { & $verify -ReleaseDir $outDir }

Write-Host ("Release package written: " + $outDir)
Write-Host ("Version=" + $Version + " pass=" + $passCount + " fail=" + $failCount + " skip=" + $skipCount + " unverified=" + $unverifiedCount)
Write-Host ("vapralan.exe sha256=" + $exeHash + " bytes=" + $exeBytes)
if ($apkBytes -gt 0) { Write-Host ("APK sha256=" + $apkHash + " bytes=" + $apkBytes) }
Write-Host ("iOS source zip sha256=" + $iosHash + " bytes=" + $iosBytes)
Write-Host "No IPA was created; iOS device signing is BLOCKED until Apple signing secrets are configured."

try { if ($work -and (Test-Path -LiteralPath $work)) { Remove-Item -LiteralPath $work -Recurse -Force } } catch {}
