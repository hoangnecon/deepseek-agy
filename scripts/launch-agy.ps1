# Thin convenience wrapper: `scripts\launch-agy.ps1` == `deepseek-agy launch`.
# The API key does not need to be exported when it was stored with `deepseek-agy auth login`.
# Works in Windows PowerShell 5.1+ and PowerShell 7+.

$Root = Split-Path -Parent $PSScriptRoot
$LocalBin = Join-Path $Root 'deepseek-agy.exe'

# 1. A binary built in this checkout is the freshest thing to run.
if (Test-Path -LiteralPath $LocalBin -PathType Leaf) {
    & $LocalBin 'launch' @args
    exit $LASTEXITCODE
}

# 2. An installed binary on PATH.
$Installed = Get-Command -Name 'deepseek-agy' -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if ($null -ne $Installed) {
    & $Installed.Source 'launch' @args
    exit $LASTEXITCODE
}

# 3. Build straight from source without installing anything.
$GoExe = $null
$GoCmd = Get-Command -Name 'go' -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if ($null -ne $GoCmd) {
    $GoExe = $GoCmd.Source
} else {
    $Candidates = @()
    if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
        $Candidates += (Join-Path $env:ProgramFiles 'Go\bin\go.exe')
    }
    $Candidates += 'C:\Program Files\Go\bin\go.exe'
    foreach ($Candidate in $Candidates) {
        if (Test-Path -LiteralPath $Candidate -PathType Leaf) {
            $GoExe = $Candidate
            break
        }
    }
}

if ($null -ne $GoExe) {
    Push-Location -LiteralPath $Root
    try {
        & $GoExe 'run' './cmd/deepseek-agy' 'launch' @args
        $ExitCode = $LASTEXITCODE
    } finally {
        Pop-Location
    }
    exit $ExitCode
}

[Console]::Error.WriteLine("error: deepseek-agy not found; run '.\scripts\install.ps1' or 'go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy'")
exit 1
