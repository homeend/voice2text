# Builds voice2text for this Windows computer, gets the speech model if it is missing, and
# restarts the app if it was running. Run again after changing the code. Needs Go.
$ErrorActionPreference = 'Stop'

& (Join-Path $PSScriptRoot 'build.ps1') -Name voice2text-new
$exe = Join-Path $PSScriptRoot 'dist\voice2text.exe'
$new = Join-Path $PSScriptRoot 'dist\voice2text-new.exe'

& $new setup | Out-Host
if ($LASTEXITCODE -ne 0) { throw 'The setup failed' }

$running = @(Get-Process voice2text -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe })
if ($running) {
    $running | Stop-Process -Force
    $running | Wait-Process -Timeout 10 -ErrorAction SilentlyContinue
}
# Windows can hold on to the old file for a moment after the program ends.
for ($try = 1; ; $try++) {
    try { Copy-Item $new $exe -Force; break }
    catch { if ($try -ge 25) { throw }; Start-Sleep -Milliseconds 200 }
}
Remove-Item $new
if ($running) { Start-Process $exe }
Write-Host "Ready: $exe$(if ($running) { ' (restarted)' })"
