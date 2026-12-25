# Builds voice2text into dist\, and fetches the speech engine and models if they are missing.
# Run again after changing the code. Needs Go; no C compiler.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'  # makes downloads much faster in Windows PowerShell

$dist = Join-Path $PSScriptRoot 'dist'
$models = Join-Path $env:LOCALAPPDATA 'voice2text\models'
New-Item -ItemType Directory -Force $dist, $models | Out-Null

function Get-Verified($url, $path, $sha256) {
    $part = "$path.part"
    Invoke-WebRequest $url -OutFile $part -UseBasicParsing
    if ((Get-FileHash $part -Algorithm SHA256).Hash -ne $sha256) {
        Remove-Item $part
        throw "Checksum mismatch: $url"
    }
    Move-Item $part $path -Force
}

# 1. Speech engine (transcribe.cpp, MIT)
$engine = Join-Path $dist 'engine'
if (-not (Test-Path "$engine\transcribe.dll")) {
    Write-Host 'Downloading the speech engine (18 MB)'
    $archive = Join-Path $dist 'engine.tar.gz'
    Get-Verified 'https://github.com/handy-computer/transcribe.cpp/releases/download/v0.6.0/transcribe-native-0.6.0-windows-x86_64-cpu-vulkan.tar.gz' `
        $archive 'd30604227513b5b6545544940806379b5d4e2349efd47265d4db6611cdab453f'
    $unpacked = Join-Path $dist 'engine-unpacked'
    New-Item -ItemType Directory -Force $unpacked, $engine | Out-Null
    & "$env:SystemRoot\System32\tar.exe" -xf $archive -C $unpacked
    if ($LASTEXITCODE -ne 0) { throw 'Could not unpack the speech engine' }
    Get-ChildItem $unpacked -Recurse -Filter '*.dll' | Copy-Item -Destination $engine
    Get-ChildItem $unpacked -Recurse -Directory -Filter licenses | Copy-Item -Destination $engine -Recurse
    Remove-Item $unpacked -Recurse
    Remove-Item $archive
}

# 2. Models: reuse T3 Code's copy where there is one (a hard link takes no extra space)
$wanted = @(
    @{ File = 'cohere-transcribe-2.0-Q8_0.gguf'; Repo = 'handy-computer/cohere-transcribe-2.0-gguf'
       Revision = 'c5ee570b152bafdede71a08da15a10526d889209'; Size = 2352361856
       Hash = '5541edf296d1c2eac72aa299d653ad750dc1161c8986e1a3df560c3f1507d9ca' }
    @{ File = 'silero-vad-v6.2-F32.gguf'; Repo = 'handy-computer/silero-vad-v6.2-gguf'
       Revision = '97bbd75179f535e4708bccdf61e9278b8b60dfc7'; Size = 1241056
       Hash = '0d871a800c420fdd5d1b17a3aea4296d1c39608f0ff4a9295eb76457eb1c88e6' }
)
foreach ($m in $wanted) {
    $path = Join-Path $models $m.File
    if (Test-Path $path) { continue }
    $existing = Join-Path $env:USERPROFILE ".t3\userdata\speech\models\$($m.File)"
    if ((Test-Path $existing) -and (Get-Item $existing).Length -eq $m.Size -and
        (Get-FileHash $existing -Algorithm SHA256).Hash -eq $m.Hash) {
        Write-Host "Reusing $($m.File) from T3 Code"
        try { New-Item -ItemType HardLink -Path $path -Target $existing | Out-Null }
        catch { Copy-Item $existing $path }
    } else {
        Write-Host "Downloading $($m.File) ($([math]::Round($m.Size / 1MB)) MB)"
        Get-Verified "https://huggingface.co/$($m.Repo)/resolve/$($m.Revision)/$($m.File)" $path $m.Hash
    }
}

# 3. The app
$env:CGO_ENABLED = '0'
$exe = Join-Path $dist 'voice2text.exe'
$new = Join-Path $dist 'voice2text-new.exe'
go -C $PSScriptRoot build -trimpath -ldflags '-s -w -H=windowsgui' -o $new .
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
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
