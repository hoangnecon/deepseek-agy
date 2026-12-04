<#
.SYNOPSIS
Builds and installs (or uninstalls) deepseek-agy.exe on Windows.

.DESCRIPTION
Builds ./cmd/deepseek-agy with -trimpath and installs deepseek-agy.exe into
<Prefix>\bin (default: $env:USERPROFILE\.local\bin).

Never modifies PowerShell $PROFILE, the Windows Registry, or user/system PATH.
If <Prefix>\bin is not already on PATH, prints the manual command to add it.

.PARAMETER Prefix
Install prefix directory. The binary is placed in <Prefix>\bin\deepseek-agy.exe.
Defaults to $env:USERPROFILE\.local.

.PARAMETER Uninstall
Remove <Prefix>\bin\deepseek-agy.exe if present and exit.

.PARAMETER NoBuild
Install an existing deepseek-agy.exe from the repository root instead of running go build.

.EXAMPLE
.\scripts\install.ps1

.EXAMPLE
.\scripts\install.ps1 -Prefix C:\tools\deepseek-agy

.EXAMPLE
.\scripts\install.ps1 -NoBuild

.EXAMPLE
.\scripts\install.ps1 -Uninstall
#>

[CmdletBinding()]
param(
    [string]$Prefix = '',
    [switch]$Uninstall,
    [switch]$NoBuild
)

$ErrorActionPreference = 'Stop'

function Resolve-GoExecutable {
    $goCmd = Get-Command -Name 'go' -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -ne $goCmd) {
        return $goCmd.Source
    }

    $candidates = @()
    if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
        $candidates += (Join-Path $env:ProgramFiles 'Go\bin\go.exe')
    }
    $candidates += 'C:\Program Files\Go\bin\go.exe'

    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            return $candidate
        }
    }

    return $null
}

function Test-DirOnPath {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Directory
    )

    $target = [System.IO.Path]::GetFullPath($Directory).TrimEnd('\', '/')
    if ([string]::IsNullOrEmpty($env:PATH)) {
        return $false
    }

    foreach ($entry in ($env:PATH -split ';')) {
        $trimmed = $entry.Trim().Trim('"')
        if ([string]::IsNullOrEmpty($trimmed)) {
            continue
        }
        try {
            $normalized = [System.IO.Path]::GetFullPath($trimmed).TrimEnd('\', '/')
        } catch {
            $normalized = $trimmed.TrimEnd('\', '/')
        }
        if ([string]::Equals($normalized, $target, [System.StringComparison]::OrdinalIgnoreCase)) {
            return $true
        }
    }

    return $false
}

if ([string]::IsNullOrWhiteSpace($Prefix)) {
    $homeDir = $env:USERPROFILE
    if ([string]::IsNullOrWhiteSpace($homeDir)) {
        $homeDir = $HOME
    }
    if ([string]::IsNullOrWhiteSpace($homeDir)) {
        [Console]::Error.WriteLine('error: cannot determine default prefix (USERPROFILE is unset); specify -Prefix <dir>')
        exit 1
    }
    $Prefix = Join-Path $homeDir '.local'
}

if ([System.IO.Path]::IsPathRooted($Prefix)) {
    $ResolvedPrefix = [System.IO.Path]::GetFullPath($Prefix)
} else {
    $ResolvedPrefix = [System.IO.Path]::GetFullPath((Join-Path (Get-Location).ProviderPath $Prefix))
}

$Root = Split-Path -Parent $PSScriptRoot
$BinDir = Join-Path $ResolvedPrefix 'bin'
$DestBin = Join-Path $BinDir 'deepseek-agy.exe'

if ($Uninstall) {
    if (Test-Path -LiteralPath $DestBin -PathType Leaf) {
        Remove-Item -LiteralPath $DestBin -Force
        Write-Output "removed $DestBin"
    } else {
        Write-Output "not installed: $DestBin"
    }
    exit 0
}

if (-not (Test-Path -LiteralPath $BinDir -PathType Container)) {
    New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
}

if ($NoBuild) {
    $LocalBin = Join-Path $Root 'deepseek-agy.exe'
    if (-not (Test-Path -LiteralPath $LocalBin -PathType Leaf)) {
        [Console]::Error.WriteLine("error: prebuilt binary not found at '$LocalBin'; omit -NoBuild or run 'go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy'")
        exit 1
    }
    $srcFull = [System.IO.Path]::GetFullPath($LocalBin)
    $dstFull = [System.IO.Path]::GetFullPath($DestBin)
    if (-not [string]::Equals($srcFull, $dstFull, [System.StringComparison]::OrdinalIgnoreCase)) {
        Copy-Item -LiteralPath $LocalBin -Destination $DestBin -Force
    }
} else {
    $GoExe = Resolve-GoExecutable
    if ($null -eq $GoExe) {
        [Console]::Error.WriteLine("error: Go toolchain not found on PATH or in 'C:\Program Files\Go\bin\go.exe'; install Go 1.26+ or pass -NoBuild with a prebuilt deepseek-agy.exe")
        exit 1
    }

    Push-Location -LiteralPath $Root
    try {
        & $GoExe 'build' '-trimpath' '-o' $DestBin './cmd/deepseek-agy'
        $BuildExit = $LASTEXITCODE
    } finally {
        Pop-Location
    }

    if ($BuildExit -ne 0) {
        exit $BuildExit
    }
}

Write-Output "installed $DestBin"

if (-not (Test-DirOnPath -Directory $BinDir)) {
    $escapedBinDir = $BinDir -replace "'", "''"
    Write-Output ''
    Write-Output "Note: '$BinDir' is not currently on PATH (install.ps1 does not modify `$PROFILE, the Registry, or PATH)."
    Write-Output 'Add it for this PowerShell session:'
    Write-Output "  `$env:PATH = '$escapedBinDir;' + `$env:PATH"
    Write-Output 'Or add it permanently for your user account (then open a new terminal):'
    Write-Output "  `$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')"
    Write-Output "  [Environment]::SetEnvironmentVariable('Path', (@('$escapedBinDir', `$userPath) | Where-Object { `$_ }) -join ';', 'User')"
}
