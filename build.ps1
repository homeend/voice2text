# Builds the downloads into dist\: voice2text.exe, or voice2text-linux.tar.gz.
#   build.ps1 [-System windows|linux] [-Version v1.2.3]
# Runs in Windows PowerShell and in PowerShell 7 on either system. Needs Go; no C compiler.
param(
    [ValidateSet('windows', 'linux')] [string]$System = $(if ($IsLinux) { 'linux' } else { 'windows' }),
    [string]$Version = $(git -C $PSScriptRoot describe --tags --always --dirty)
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'  # makes downloads much faster in Windows PowerShell

$tar = if ($IsLinux) { 'tar' } else { "$env:SystemRoot\System32\tar.exe" }
$dist = Join-Path $PSScriptRoot 'dist'
$bundle = Join-Path $PSScriptRoot "bundle/$System"
New-Item -ItemType Directory -Force $dist, $bundle | Out-Null

# 1. Speech engine (transcribe.cpp, MIT), which becomes part of the program
$hash = @{
    windows = 'd30604227513b5b6545544940806379b5d4e2349efd47265d4db6611cdab453f'
    linux   = '6c5825c73f98f7413c66450fabb31e9c3213434f9491356aa78e09ea8964da6d'
}[$System]
$engine = Join-Path $bundle 'engine.tar.gz'
if (-not (Test-Path $engine) -or (Get-FileHash $engine -Algorithm SHA256).Hash -ne $hash) {
    Write-Host 'Downloading the speech engine (about 20 MB)'
    Invoke-WebRequest "https://github.com/handy-computer/transcribe.cpp/releases/download/v0.6.0/transcribe-native-0.6.0-$System-x86_64-cpu-vulkan.tar.gz" -OutFile $engine -UseBasicParsing
    if ((Get-FileHash $engine -Algorithm SHA256).Hash -ne $hash) { Remove-Item $engine; throw 'Checksum mismatch: speech engine' }
}

# 2. The Visual C++ runtime, which the engine needs and new Windows computers lack. Visual
#    Studio has the copy that may be passed on.
if ($System -eq 'windows') {
    $runtime = Get-ChildItem "$env:ProgramFiles\Microsoft Visual Studio\*\*\VC\Redist\MSVC\*\x64\Microsoft.VC*.CRT" -Directory -ErrorAction SilentlyContinue |
        Sort-Object { (Get-Item "$($_.FullName)\msvcp140.dll").VersionInfo.FileVersionRaw } | Select-Object -Last 1
    if ($runtime) {
        foreach ($file in 'msvcp140.dll', 'vcruntime140.dll', 'vcruntime140_1.dll') { Copy-Item (Join-Path $runtime.FullName $file) $bundle }
        Write-Host "Visual C++ runtime from $($runtime.FullName)"
    } elseif ($env:CI) {
        throw 'The Visual C++ runtime is missing, so the program would not work on every computer'
    } else {
        Write-Host 'Without the Visual C++ runtime: this build only works on computers that have it'
    }
}

# 3. The icon and version that Windows shows for the program file
if ($System -eq 'windows') {
    $number = if ($Version -match '^v?(\d+\.\d+\.\d+)(?:-(\d+)-g)?') { "$($Matches[1]).$([int]$Matches[2])" } else { '0.0.0.0' }
    go -C $PSScriptRoot run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest gui --icon ui/icon.png `
        --product-name voice2text --file-description voice2text --copyright 'MIT licence' --original-filename voice2text.exe `
        --product-version $number --file-version $number
    if ($LASTEXITCODE -ne 0) { throw 'Could not make the icon' }
}

$before = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
try {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $System, 'amd64', '0'

    # 4. Licences of the Go libraries, which must come with the program
    $licences = foreach ($module in "Go $(go env GOROOT)", (go -C $PSScriptRoot list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . | Sort-Object -Unique)) {
        foreach ($line in $module) {
            $title, $folder = $line -split ' ', 2
            foreach ($file in Get-ChildItem $folder -File | Where-Object Name -Match '^(LICENSE|NOTICE)') {
                "==== $title $($file.Name)", [IO.File]::ReadAllText($file.FullName)
            }
        }
    }
    [IO.File]::WriteAllText((Join-Path $bundle 'licenses-go.txt'), ($licences -join "`n"))

    # 5. The program
    $flags = "-s -w -X main.version=$Version"
    if ($System -eq 'windows') {
        $output = Join-Path $dist 'voice2text.exe'
        $flags += ' -H=windowsgui'
        # Windows can't replace a program that is running, but it can rename it.
        Remove-Item (Join-Path $dist 'voice2text-old*.exe') -ErrorAction SilentlyContinue
        if (Test-Path $output) {
            try { Remove-Item $output } catch { Rename-Item $output "voice2text-old-$(Get-Random).exe" }
        }
    } else {
        $folder = Join-Path $dist 'voice2text-linux'
        if (Test-Path $folder) { Remove-Item $folder -Recurse }
        New-Item -ItemType Directory $folder | Out-Null
        $output = Join-Path $folder 'voice2text'
    }
    go -C $PSScriptRoot build -trimpath -ldflags $flags -o $output .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
} finally { $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $before }

if ($System -eq 'linux') {
    # A Windows line ending would stop the script from running.
    $script = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'linux/install.sh')).Replace("`r", '')
    [IO.File]::WriteAllText((Join-Path $folder 'install.sh'), $script)
    if ($IsLinux) { chmod +x "$folder/install.sh" }
    $output = "$folder.tar.gz"
    & $tar -czf $output -C $dist voice2text-linux
    if ($LASTEXITCODE -ne 0) { throw 'Could not write the package' }
}
Write-Host "Built $Version`: $output ($([math]::Round((Get-Item $output).Length / 1MB)) MB)"
