param(
  [string]$RustBinDir = "",
  [string]$PtySha256 = "",
  [string]$WatcherSha256 = "",
  [string]$ConptyDllSha256 = "",
  [string]$OpenConsoleSha256 = "",
  [string]$OutputDir = ""
)

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$GorcaDir = (Resolve-Path (Join-Path $ScriptDir "..")).Path
Set-Location $GorcaDir

Write-Host "==> Staging windows-amd64 native Go orcad + Go orca CLI + Rust PTY/sidecar (zero Node/Bun)"
$stageArgs = @("run", ".\scripts\stage-native-orcad.go", "-target", "windows-amd64")
if ($RustBinDir -ne "") { $stageArgs += @("-rust-bin-dir", $RustBinDir) }
if ($PtySha256 -ne "") { $stageArgs += @("-pty-sha256", $PtySha256) }
if ($WatcherSha256 -ne "") { $stageArgs += @("-watcher-sha256", $WatcherSha256) }
if ($ConptyDllSha256 -ne "") { $stageArgs += @("-conpty-dll-sha256", $ConptyDllSha256) }
if ($OpenConsoleSha256 -ne "") { $stageArgs += @("-openconsole-sha256", $OpenConsoleSha256) }
& go @stageArgs
if ($LASTEXITCODE -ne 0) { throw "stage-native-orcad.go failed" }

Write-Host "==> Building Gorca Windows x64 MyGo desktop + NSIS installer (CGO_ENABLED=0, WebView enabled, -tags=mygo_noinspector)"
$env:CGO_ENABLED = "0"
$env:GOFLAGS = "-tags=mygo_noinspector"
$mygoArgs = @("tool", "mygo", "build", "-platform", "windows/amd64")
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

$env:GOFLAGS = ""
$StagedWinBundle = Join-Path $TargetDist "windows-amd64\resources\orcad"
if (-not (Test-Path $StagedWinBundle)) {
  $StagedWinBundle = Join-Path $GorcaDir "resources\windows-amd64\orcad"
}
Write-Host "==> Verifying packaged Windows bundle manifest & PE headers at $StagedWinBundle"
& go run .\scripts\verify-packaged-bundle.go -bundle-dir $StagedWinBundle
if ($LASTEXITCODE -ne 0) { throw "verify-packaged-bundle.go failed" }

Get-ChildItem $TargetDist
