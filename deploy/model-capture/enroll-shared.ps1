[CmdletBinding()]
param([ValidateRange(5,300)][int]$TimeoutSeconds = 300)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/profile.ps1"
$target = Join-Path $PSScriptRoot '.env'
if (Test-Path -LiteralPath "$PSScriptRoot/.env.local") { return }
$replace = $false
if (Test-Path -LiteralPath $target) {
    $prior = Read-CaptureSettings $target shared
    if ($prior.MODEL_BSS_AGENT_EXECUTION_TOKEN -cnotmatch '^dev\.\d+\.[a-f0-9]{32}\.(\d{10})\.[a-f0-9]{64}$') { return }
    if ([long]$Matches[1] -gt [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()) { return }
    $hash = (Get-FileHash -LiteralPath $target).Hash
    $origin = $prior.MODEL_BSS_AGENT_WEB_ORIGIN
    $replace = $true
} else {
    $lines = @([IO.File]::ReadAllLines("$PSScriptRoot/.env.example") -cmatch '^MODEL_BSS_AGENT_WEB_ORIGIN=')
    if ($lines.Count -ne 1) { throw 'Invalid shared Agent template.' }
    $origin = ($lines[0] -split '=',2)[1]
}
if ($origin -cnotmatch '^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$' -or
    ![Uri]::IsWellFormedUriString($origin,[UriKind]::Absolute) -or ([Uri]$origin).Port -lt 1) {
    throw 'Shared enrollment requires the team HTTPS origin.'
}

function Invoke-CaptureRegistrationRequest([string]$Route,[string]$Scheme,[string]$Credential) {
    $method = if ($Route -eq 'enroll') { [Net.Http.HttpMethod]::Post } else { [Net.Http.HttpMethod]::Get }
    $request = [Net.Http.HttpRequestMessage]::new($method,"$origin/internal/bss/model-capture/$Route")
    try {
        $request.Headers.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new($Scheme,$Credential)
        $response = $client.SendAsync($request).GetAwaiter().GetResult()
        if ([int]$response.StatusCode -notin 200,202) { throw 'Request rejected' }
        $data = $response.Content.ReadAsStringAsync().GetAwaiter().GetResult() | ConvertFrom-Json
        return @{Status=[int]$response.StatusCode;Data=$data}
    } catch {
        throw "Shared Agent $Route failed. Check the HTTPS gateway, certificate and test enrollment configuration."
    } finally {
        if ($response) { $response.Dispose() }
        $request.Dispose()
    }
}

Add-Type -AssemblyName System.Net.Http
$handler = [Net.Http.HttpClientHandler]::new()
$handler.AllowAutoRedirect = $false
$handler.UseCookies = $false
$client = [Net.Http.HttpClient]::new($handler)
$client.Timeout = [TimeSpan]::FromSeconds(6)
$client.MaxResponseContentBufferSize = 131072
$random = [Security.Cryptography.RandomNumberGenerator]::Create()
$bytes = New-Object byte[] 32
try { $random.GetBytes($bytes) } finally { $random.Dispose() }
$secret = [BitConverter]::ToString($bytes).Replace('-','').ToLowerInvariant()
$deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
$code = $null
try {
    do {
        $reply = Invoke-CaptureRegistrationRequest enroll Pair $secret
        if ($reply.Status -eq 200) { break }
        if ($reply.Data.code -cnotmatch '^[A-F0-9]{12}$' -or
            $reply.Data.approvalUrl -cnotmatch '^https://[a-z0-9.-]+(:[0-9]{1,5})?/employee/capture-pair$') {
            throw 'Invalid pairing challenge.'
        }
        if (!$code) {
            $code = $reply.Data.code
            Write-Host "Approve only on the Agent hosted on the company test server: $($reply.Data.approvalUrl)"
            Write-Host "Pairing code (5 minutes): $code"
        } elseif ($reply.Data.code -cne $code) { throw 'Pairing expired. Retry initialization.' }
        Start-Sleep -Seconds 3
    } while ([DateTime]::UtcNow -lt $deadline)
    if (!$code -or $reply.Status -ne 200) { throw 'Pairing timed out. No configuration changed.' }
    $token = $reply.Data.token
    if ($token -isnot [string] -or $token -cnotmatch '^dev\.[1-9]\d{0,15}\.[a-f0-9]{32}\.(\d{10})\.[a-f0-9]{64}$' -or
        [long]$Matches[1] -le [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()) { throw 'Invalid enrollment response.' }
    $caps = Invoke-CaptureRegistrationRequest capabilities Bearer $token
    if ($caps.Status -ne 200 -or $caps.Data.protocol -cne 'capture-execution-v1' -or
        $caps.Data.supportsVendorSources -isnot [bool] -or !$caps.Data.supportsVendorSources -or
        $caps.Data.vendors -isnot [array] -or !$caps.Data.vendors.Count) { throw 'Incompatible Agent.' }
} finally { $client.Dispose() }

$temp = Join-Path $PSScriptRoot ('.enrollment-' + [Guid]::NewGuid() + '.env')
try {
    $file = [IO.File]::Open($temp,'CreateNew','Write','None')
    try {
        if ([IO.Path]::DirectorySeparatorChar -eq '/') { [IO.File]::SetUnixFileMode($temp,'UserRead, UserWrite') }
        $content = [Text.Encoding]::ASCII.GetBytes("MODEL_BSS_AGENT_WEB_ORIGIN=$origin" + [char]10 + "MODEL_BSS_AGENT_EXECUTION_TOKEN=$token" + [char]10)
        $file.Write($content,0,$content.Length)
    } finally { $file.Dispose() }
    if (Test-Path -LiteralPath "$PSScriptRoot/.env.local") { throw 'Local pairing now takes precedence.' }
    if ($replace) {
        if ($hash -ne (Get-FileHash -LiteralPath $target).Hash) { throw 'Configuration changed during pairing.' }
        [IO.File]::Replace($temp,$target,[NullString]::Value)
    } else { [IO.File]::Move($temp,$target) }
    Write-Host 'Paired with the Agent on the test server. Restart the BSS API to load the configuration.'
} finally {
    if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp }
}
