# Builds dist\voice2text-linux.tar.gz on Windows. Copy it to the Ubuntu computer, then:
#   tar xf voice2text-linux.tar.gz && bash voice2text-linux/install.sh
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$folder = Join-Path $PSScriptRoot 'dist\voice2text-linux'
New-Item -ItemType Directory -Force $folder | Out-Null

$engine = Join-Path $folder 'engine.tar.gz'
$hash = '6c5825c73f98f7413c66450fabb31e9c3213434f9491356aa78e09ea8964da6d'
if (-not (Test-Path $engine) -or (Get-FileHash $engine -Algorithm SHA256).Hash -ne $hash) {
    Write-Host 'Downloading the speech engine (22 MB)'
    Invoke-WebRequest 'https://github.com/handy-computer/transcribe.cpp/releases/download/v0.6.0/transcribe-native-0.6.0-linux-x86_64-cpu-vulkan.tar.gz' -OutFile $engine -UseBasicParsing
    if ((Get-FileHash $engine -Algorithm SHA256).Hash -ne $hash) { Remove-Item $engine; throw 'Checksum mismatch: speech engine' }
}

$before = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
try {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = 'linux', 'amd64', '0'
    go -C $PSScriptRoot build -trimpath -ldflags '-s -w' -o "$folder\voice2text" .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
} finally { $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $before }

# A Windows line ending would stop the script from running.
$script = [IO.File]::ReadAllText("$PSScriptRoot\linux\install.sh").Replace("`r", '')
[IO.File]::WriteAllText("$folder\install.sh", $script)

$package = "$folder.tar.gz"
& "$env:SystemRoot\System32\tar.exe" -czf $package -C (Split-Path $folder) voice2text-linux
if ($LASTEXITCODE -ne 0) { throw 'Could not write the package' }
Write-Host "Ready: $package ($([math]::Round((Get-Item $package).Length / 1MB)) MB)"
