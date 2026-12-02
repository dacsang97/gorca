$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$GorcaDir = Resolve-Path (Join-Path $ScriptDir "..")
Set-Location $GorcaDir

Write-Host "==> Staging windows-amd64 orcad + sibling pinned Node runtime"
if ($args -contains "--from-local") {
  node .\scripts\bundle-orcad.mjs --platform windows-amd64 @args
} else {
  node .\scripts\fetch-orcad.mjs --platform windows-amd64 @args
}

Write-Host "==> Building Gorca Windows x64 NSIS installer with CGO_ENABLED=0 and -tags mygo_nowebview,mygo_noinspector"
$env:CGO_ENABLED = "0"
$env:GOFLAGS = "-tags=mygo_nowebview,mygo_noinspector"
go tool mygo build -platform windows/amd64

Write-Host "==> Package output in $GorcaDir\dist\"
Get-ChildItem (Join-Path $GorcaDir "dist")
