param(
    [string]$FromSource = '',
    [switch]$NoSetup,
    [switch]$InsecureSkipVerify,
    [string]$DownloadBase = ''
)

Set-StrictMode -Version 2
$ErrorActionPreference = 'Stop'

[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

function Get-EnvOrEmpty([string]$Name) {
    $value = [Environment]::GetEnvironmentVariable($Name)
    if ($null -eq $value) {
        return ''
    }
    return $value
}

function Read-YesNo([string]$Prompt) {
    try {
        if ([Console]::IsInputRedirected) {
            return $false
        }
    } catch {
        return $false
    }
    $answer = Read-Host $Prompt
    if ($null -eq $answer) {
        return $false
    }
    $normalized = $answer.Trim().ToLowerInvariant()
    return ($normalized -eq 'y' -or $normalized -eq 'yes')
}

$archEnv = Get-EnvOrEmpty 'PROCESSOR_ARCHITECTURE'
if (($archEnv -eq '' -or $archEnv -eq 'x86') -and (Get-EnvOrEmpty 'PROCESSOR_ARCHITEW6432') -ne '') {
    $archEnv = Get-EnvOrEmpty 'PROCESSOR_ARCHITEW6432'
}
$arch = ''
if ($archEnv -eq 'AMD64') {
    $arch = 'amd64'
} elseif ($archEnv -eq 'ARM64') {
    $arch = 'arm64'
} else {
    throw "Unsupported processor architecture: $archEnv"
}

$installDir = Get-EnvOrEmpty 'MUSTER_INSTALL_DIR'
if ($installDir -eq '') {
    $localAppData = Get-EnvOrEmpty 'LOCALAPPDATA'
    if ($localAppData -eq '') {
        throw 'LOCALAPPDATA is not set; set MUSTER_INSTALL_DIR'
    }
    $installDir = Join-Path (Join-Path $localAppData 'Programs') 'muster'
}

$tempDir = Join-Path ([System.IO.Path]::GetTempPath()) ('muster-install-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempDir -Force | Out-Null

try {
    if ($FromSource -ne '') {
        if (-not (Test-Path -LiteralPath $FromSource -PathType Container)) {
            throw "Source directory not found: $FromSource"
        }
        $goCmd = Get-Command go -ErrorAction SilentlyContinue
        if ($null -eq $goCmd) {
            throw '-FromSource requires go on PATH'
        }
        $built = Join-Path $tempDir 'muster.exe'
        $oldCgo = Get-EnvOrEmpty 'CGO_ENABLED'
        $env:CGO_ENABLED = '0'
        try {
            Push-Location -LiteralPath $FromSource
            try {
                & go build -o $built ./cmd/muster
                if ($LASTEXITCODE -ne 0) {
                    throw 'go build failed'
                }
            } finally {
                Pop-Location
            }
        } finally {
            if ($oldCgo -eq '') {
                Remove-Item Env:\CGO_ENABLED -ErrorAction SilentlyContinue
            } else {
                $env:CGO_ENABLED = $oldCgo
            }
        }
        $sourceExe = $built
    } else {
        $base = $DownloadBase
        if ($base -eq '') {
            $base = Get-EnvOrEmpty 'MUSTER_DOWNLOAD_BASE'
        }
        if ($base -eq '') {
            $base = 'https://github.com/eggoor/muster/releases/latest/download'
        }
        $base = $base.TrimEnd('/')
        $asset = 'muster_windows_' + $arch + '.exe'
        $downloaded = Join-Path $tempDir $asset
        try {
            Invoke-WebRequest -UseBasicParsing -Uri ($base + '/' + $asset) -OutFile $downloaded
        } catch {
            throw "Failed to download $base/$asset : $($_.Exception.Message)"
        }

        if (-not $InsecureSkipVerify) {
            $sumsPath = Join-Path $tempDir 'SHA256SUMS'
            try {
                Invoke-WebRequest -UseBasicParsing -Uri ($base + '/SHA256SUMS') -OutFile $sumsPath
            } catch {
                throw "Failed to download $base/SHA256SUMS : $($_.Exception.Message)"
            }
            $expected = ''
            $lines = Get-Content -LiteralPath $sumsPath
            if ($null -ne $lines) {
                foreach ($line in $lines) {
                    $trimmed = $line.Trim()
                    if ($trimmed -eq '') {
                        continue
                    }
                    $parts = $trimmed -split '\s+'
                    if ($parts.Length -lt 2) {
                        continue
                    }
                    $name = $parts[1]
                    if ($name.StartsWith('*')) {
                        $name = $name.Substring(1)
                    }
                    if ($name -eq $asset) {
                        $expected = $parts[0].ToLowerInvariant()
                        break
                    }
                }
            }
            if ($expected -eq '') {
                throw "No checksum for $asset in SHA256SUMS"
            }
            $actual = (Get-FileHash -LiteralPath $downloaded -Algorithm SHA256).Hash.ToLowerInvariant()
            if ($actual -ne $expected) {
                throw "Checksum mismatch for $asset (expected $expected, got $actual)"
            }
            Write-Host 'Checksum verified.'
        } else {
            Write-Warning 'Skipping checksum verification because -InsecureSkipVerify was given.'
        }
        $sourceExe = $downloaded
    }

    if (-not (Test-Path -LiteralPath $installDir)) {
        New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    }
    $target = Join-Path $installDir 'muster.exe'
    $tempTarget = Join-Path $installDir ('muster.exe.tmp.' + [Guid]::NewGuid().ToString('N'))
    Copy-Item -LiteralPath $sourceExe -Destination $tempTarget -Force
    try {
        Move-Item -LiteralPath $tempTarget -Destination $target -Force
    } catch {
        if (Test-Path -LiteralPath $tempTarget) {
            Remove-Item -LiteralPath $tempTarget -Force
        }
        throw
    }
    Write-Host "Installed muster to $target"

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if ($null -eq $userPath) {
        $userPath = ''
    }
    $onUserPath = $false
    if ($userPath -ne '') {
        $entries = $userPath.Split(';')
        foreach ($entry in $entries) {
            if ($entry -ne '' -and $entry.TrimEnd('\') -ieq $installDir.TrimEnd('\')) {
                $onUserPath = $true
                break
            }
        }
    }
    if (-not $onUserPath) {
        $addPath = Read-YesNo "Add $installDir to your user PATH? [y/N]"
        if ($addPath) {
            $newPath = $installDir
            if ($userPath.Trim() -ne '') {
                $newPath = $userPath.TrimEnd(';') + ';' + $installDir
            }
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
            Write-Host "Added $installDir to your user PATH. Open a new terminal to use it."
        } else {
            Write-Host "Add $installDir to your PATH to run 'muster' from a new terminal."
        }
    }

    if (-not $NoSetup) {
        $runSetup = Read-YesNo 'Run "muster setup" now? [y/N]'
        if ($runSetup) {
            & $target setup
            if ($LASTEXITCODE -ne 0) {
                exit $LASTEXITCODE
            }
        }
    }
} finally {
    if (Test-Path -LiteralPath $tempDir) {
        Remove-Item -LiteralPath $tempDir -Recurse -Force
    }
}
