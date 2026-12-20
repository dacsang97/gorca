param(
  [string]$OutputDir = ""
)

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$GorcaDir = (Resolve-Path (Join-Path $ScriptDir "..")).Path
Set-Location $GorcaDir

# orcad must know its own desktop (it accepts no other as the owner's app), so the desktop is built
# first and its signature-independent digest embedded in orcad; orcad then goes into the final
# build. The desktop executable does not hold orcad (a resource beside it), so both builds give the
# same digest, and the final one is checked against it.
function Get-DesktopDigest([string]$Dist) {
  $exe = Get-ChildItem -Path (Join-Path $Dist "windows-amd64") -File -Filter "gorca.exe" | Select-Object -First 1
  if (-not $exe) { throw "gorca.exe not found in $Dist\windows-amd64" }
  $saved = $env:GOFLAGS; $env:GOFLAGS = ""
  $d = & go run .\scripts\desktop-digest.go $exe.FullName
  $env:GOFLAGS = $saved
  if ($LASTEXITCODE -ne 0) { throw "desktop-digest.go failed" }
  return $d.Trim()
}

Write-Host "==> Staging windows-amd64 Go orcad (without the digest, for the first build)"
& go run .\scripts\stage-native-orcad.go -target windows-amd64
if ($LASTEXITCODE -ne 0) { throw "stage-native-orcad.go failed" }

Write-Host "==> Building the GOrca desktop first (not shipped) to embed its digest in orcad"
$env:CGO_ENABLED = "0"
$env:GOFLAGS = "-tags=mygo_noinspector"
$FirstDir = Join-Path ([System.IO.Path]::GetTempPath()) ([System.IO.Path]::GetRandomFileName())
& go run ./scripts/build-windows.go build -platform windows/amd64 -skip-installer -o $FirstDir
if ($LASTEXITCODE -ne 0) { throw "first mygo build windows/amd64 failed" }
$DesktopDigest = Get-DesktopDigest $FirstDir
Remove-Item -Recurse -Force $FirstDir
Write-Host "==> Desktop digest $DesktopDigest"

Write-Host "==> Staging windows-amd64 Go orcad with the desktop's digest"
$env:GOFLAGS = ""
& go run .\scripts\stage-native-orcad.go -target windows-amd64 -desktop-digest $DesktopDigest
if ($LASTEXITCODE -ne 0) { throw "stage-native-orcad.go failed" }

Write-Host "==> Building GOrca Windows x64 MyGo desktop + NSIS installer (CGO_ENABLED=0, WebView enabled, -tags=mygo_noinspector)"
$env:CGO_ENABLED = "0"
$env:GOFLAGS = "-tags=mygo_noinspector"
$mygoArgs = @("run", "./scripts/build-windows.go", "build", "-platform", "windows/amd64")
if ($OutputDir -ne "") { $mygoArgs += @("-o", $OutputDir) }
& go @mygoArgs
if ($LASTEXITCODE -ne 0) { throw "mygo build windows/amd64 failed" }

$TargetDist = if ($OutputDir -ne "") { $OutputDir } else { (Join-Path $GorcaDir "dist") }
Write-Host "==> Verifying packaged output in $TargetDist contains zero Node/Bun runtimes"
$badFiles = Get-ChildItem -Path $TargetDist -Recurse -File -ErrorAction SilentlyContinue | Where-Object {
  $_.Name -ieq "node.exe" -or $_.Name -ieq "bun.exe" -or $_.Name -ieq "orcad.js"
}
if ($badFiles) {
  throw "Forbidden Node/Bun/JS server artifact found in output: $($badFiles.FullName -join ', ')"
}

Write-Host "==> Verifying the shipped desktop is the one orcad knows"
$FinalDigest = Get-DesktopDigest $TargetDist
if ($FinalDigest -ne $DesktopDigest) { throw "the shipped desktop ($FinalDigest) is not the one orcad knows ($DesktopDigest); the build is not reproducible" }

$env:GOFLAGS = ""
$StagedWinBundle = Join-Path $TargetDist "windows-amd64\gorcad-payload"
Write-Host "==> Verifying packaged Windows bundle manifest & PE headers at $StagedWinBundle"
& go run .\scripts\verify-packaged-bundle.go -bundle-dir $StagedWinBundle
if ($LASTEXITCODE -ne 0) { throw "verify-packaged-bundle.go failed" }

Get-ChildItem $TargetDist
