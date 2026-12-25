# Builds voice2text and installs it on this Windows computer, over an older one. It gets the
# speech model if that is missing. Run again after changing the code. Needs Go.
$ErrorActionPreference = 'Stop'

$exe = Join-Path $PSScriptRoot 'dist\voice2text.exe'
Get-Process voice2text -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe } | Stop-Process -Force
& (Join-Path $PSScriptRoot 'build.ps1')

foreach ($step in 'setup', 'install') {
    & $exe $step | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Failed: $step" }
}
Write-Host 'Installed and running'
