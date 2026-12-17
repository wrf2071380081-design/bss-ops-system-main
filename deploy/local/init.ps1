[CmdletBinding()]
param(
    [ValidatePattern('^[a-z][a-z0-9-]{1,34}$')][string]$Instance = 'bss-local',
    [ValidateRange(1024,65535)][int]$ApiPort = 8080,
    [ValidateRange(1024,65535)][int]$WebPort = 5173,
    [ValidateRange(1024,65535)][int]$DbPort = 5433,
    [switch]$Build,
    [switch]$Pairing,
    [switch]$SkipSharedAgent
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/stack.ps1"
Assert-LocalBssHost $Instance
$file = Join-Path $PSScriptRoot '.env'
if (-not (Test-Path -LiteralPath $file)) {
    $volumes = docker volume ls -q --filter "label=com.docker.compose.project=$Instance-main"
    if ($LASTEXITCODE -or $volumes) { throw 'Existing database or unavailable Docker. Restore deploy/local/.env before continuing.' }
    if (@(@($ApiPort,$WebPort,$DbPort) | Sort-Object -Unique).Count -ne 3) { throw 'Assign distinct local ports.' }
    $bytes = New-Object byte[] 32
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
    $password = [BitConverter]::ToString($bytes).Replace('-','').ToLowerInvariant()
    $data = "BSS_DB_PASSWORD=$password`nBSS_API_PORT=$ApiPort`nBSS_WEB_PORT=$WebPort`nBSS_DB_PORT=$DbPort`n"
    $stream = [IO.File]::Open($file,'CreateNew','Write','None')
    try {
        if ([IO.Path]::DirectorySeparatorChar -eq '/') { [IO.File]::SetUnixFileMode($file, 'UserRead, UserWrite') }
        $encoded = [Text.Encoding]::ASCII.GetBytes($data)
        $stream.Write($encoded,0,$encoded.Length)
    } finally { $stream.Dispose() }
}
if (!$Pairing -and !$SkipSharedAgent -and !(Test-Path -LiteralPath "$PSScriptRoot/../model-capture/.env.local")) {
    try { & "$PSScriptRoot/../model-capture/enroll-shared.ps1" }
    catch { Write-Warning "Shared Agent not enrolled. Run init.ps1 again when ready. $($_.Exception.Message)" }
}
& "$PSScriptRoot/start.ps1" -Instance $Instance -Build:$Build -Pairing:$Pairing
