@echo off
rem Removes voice2text from this Windows computer, with its settings, history and speech model.
rem Double-click it. The part below the marker is PowerShell.
set "SELF=%~f0"
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-Expression ([IO.File]::ReadAllText($env:SELF) -split '(?m)^#POWERSHELL\r?$', 2)[1]"
pause
exit /b

#POWERSHELL
$data = "$env:LOCALAPPDATA\voice2text"
$program = "$env:LOCALAPPDATA\Programs\voice2text"
$key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\voice2text'
$running = @(Get-Process voice2text* -ErrorAction SilentlyContinue)
$files = @($running.Path | Where-Object { $_ } | Select-Object -Unique)
$shortcuts = @(Get-ChildItem ([Environment]::GetFolderPath('Startup')) -Filter 'voice2text*.lnk' | ForEach-Object FullName)
$shortcuts += 'Programs', 'Desktop' | ForEach-Object { "$([Environment]::GetFolderPath($_))\voice2text.lnk" } | Where-Object { Test-Path $_ }
$icons = @(Get-ChildItem 'HKCU:\Control Panel\NotifyIconSettings' -ErrorAction SilentlyContinue |
    Where-Object { $_.GetValue('ExecutablePath') -like '*\voice2text*.exe' })

Write-Host 'This deletes voice2text with all its settings, history and the speech model:'
@($data, $program) + $files + $shortcuts | Where-Object { Test-Path -LiteralPath $_ } | ForEach-Object { Write-Host "  $_" }
if ((Read-Host 'Type yes to delete them') -ne 'yes') { Write-Host 'Nothing was deleted.'; return }

$running | Stop-Process -Force -ErrorAction SilentlyContinue
# The app's Edge windows keep files open.
Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" |
    Where-Object { "$($_.CommandLine)".Contains("$data\windows") } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }

$left = @()
foreach ($path in @($data, $program) + $files + $shortcuts) {
    for ($try = 0; (Test-Path -LiteralPath $path) -and $try -lt 10; $try++) {
        if (Test-Path -LiteralPath $path -PathType Container) { cmd /c rd /s /q "\\?\$path" 2>$null } # also takes very long paths
        else { Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue }
        if (Test-Path -LiteralPath $path) { Start-Sleep -Milliseconds 500 }
    }
    if (Test-Path -LiteralPath $path) { $left += $path }
}
# What Windows remembers about the icon near the clock.
$icons | Remove-Item -Recurse -ErrorAction SilentlyContinue
Remove-Item $key -ErrorAction SilentlyContinue

if ($left) { Write-Host 'Could not delete:'; $left | ForEach-Object { Write-Host "  $_" } }
else { Write-Host 'voice2text is removed.' }
Write-Host 'Delete the voice2text.exe you downloaded yourself, if you still have it.'
