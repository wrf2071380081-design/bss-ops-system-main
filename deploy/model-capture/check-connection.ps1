[CmdletBinding(DefaultParameterSetName='Host')]
param(
    [Parameter(ParameterSetName='Docker', Mandatory)]
    [ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_.-]*$')][string]$ContainerId,
    [Parameter(ParameterSetName='Host')][ValidateRange(1,65535)][int]$AgentPort = 3080
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'profile.ps1')
$selected = Get-ModelCaptureProfile
if ($selected.Mode -eq 'disabled') {
    Write-Host 'No model capture profile configured. Connection check skipped.'
    return
}
if ($selected.Mode -eq 'config') {
    if ($ContainerId) {
        docker exec $ContainerId /app/server --check-capture
        if ($LASTEXITCODE) { throw 'Check bss_agent in config.yaml, VPN and access token.' }
    } else {
        Push-Location -LiteralPath "$PSScriptRoot/../../model-pricing-backend"
        try {
            go run ./cmd/server --check-capture
            if ($LASTEXITCODE) { throw 'Check bss_agent in config.yaml, VPN and access token.' }
        } finally { Pop-Location }
    }
    return
}
$settings = Read-CaptureSettings $selected.EnvFile $selected.Mode
$origin = $settings.MODEL_BSS_AGENT_WEB_ORIGIN
$token = $settings.MODEL_BSS_AGENT_EXECUTION_TOKEN
$path = '/internal/bss/model-capture/capabilities'
if ($ContainerId) {
    # Check the running API's exact configuration before sending its token.
    # Only a digest and fixed shell code enter docker exec. curl reads its header from stdin.
    if ($selected.Mode -eq 'local') { $origin = 'http://bss-agent-web-http:3080' }
    $catalog = ''
    if ($selected.CatalogFile) {
        $catalog = (Read-CaptureSettings $selected.CatalogFile catalog).MODEL_BSS_AGENT_CATALOG_TOKEN
    }
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $bytes = [Text.Encoding]::UTF8.GetBytes("$origin`n$token`n$catalog`n")
        $digest = [BitConverter]::ToString($sha.ComputeHash($bytes)).Replace('-', '').ToLowerInvariant()
    } finally { $sha.Dispose() }
    $probe = @'
actual=$(printf '%s\n' "$MODEL_BSS_AGENT_WEB_ORIGIN" "$MODEL_BSS_AGENT_EXECUTION_TOKEN" "$MODEL_BSS_AGENT_CATALOG_TOKEN" | sha256sum)
[ "${actual%% *}" = EXPECTED ] || exit 42
case "$MODEL_BSS_AGENT_WEB_ORIGIN" in https://10.19.218.33|https://10.19.218.33:443|https://10.19.218.33:8443) exit 43;; esac
command -v curl >/dev/null 2>&1 || exit 43
printf 'Authorization: Bearer %s\n' "$MODEL_BSS_AGENT_EXECUTION_TOKEN" |
  curl -q -s --max-time 10 --max-filesize 131072 --header @- --write-out '\n%{http_code}' "${MODEL_BSS_AGENT_WEB_ORIGIN}ENDPOINT"
'@
    $probe = $probe.Replace('EXPECTED', $digest).Replace('ENDPOINT', $path)
    $reply = @($probe | docker exec -i $ContainerId sh -c "tr -d '\015' | sh -e" 2>$null)
    if ($LASTEXITCODE -eq 42) { throw 'The running API does not match the selected profile. Recreate it before checking.' }
    if ($LASTEXITCODE -eq 43) {
        # The API has the pinned test CA and uses the same transport as capture jobs.
        docker exec $ContainerId /app/server --check-capture
        if ($LASTEXITCODE) { throw 'Agent capabilities check failed in the API. Check the image version, network and execution token.' }
        return
    }
    if ($LASTEXITCODE -ne 0 -or $reply.Count -lt 2) { throw 'Agent request failed inside the API container. Check Docker networking, TLS and curl.' }
    $status = $reply[-1]
    $body = $reply[0..($reply.Count-2)] -join "`n"
} else {
    if ($selected.Mode -eq 'local') { $origin = "http://127.0.0.1:$AgentPort" }
    elseif ($PSBoundParameters.ContainsKey('AgentPort')) { throw '-AgentPort requires .env.local.' }
    if ($origin -eq 'https://10.19.218.33:8443') { $origin = 'https://10.19.218.33' }
    if ($origin -in 'https://10.19.218.33','https://10.19.218.33:443') {
        $ca = Join-Path $PSScriptRoot '../../model-pricing-backend/internal/api/shared-ca.crt'
        $curl = if ($env:OS -eq "Windows_NT") { "curl.exe" } else { "curl" }
        $flags = @()
        if ((& $curl -q -V)[0] -match 'Schannel') { $flags += '--ssl-revoke-best-effort' }
        $reply = @("Authorization: Bearer $token" | & $curl -q -sS --noproxy '*' --cacert $ca @flags --max-time 10 --max-filesize 131072 --header '@-' --write-out '\n%{http_code}' "$origin$path")
        if ($LASTEXITCODE -ne 0 -or $reply.Count -lt 2) { throw 'Check VPN and the shared Agent certificate.' }
        $status = $reply[-1]
        $body = $reply[0..($reply.Count-2)] -join "`n"
    } else {
        Add-Type -AssemblyName System.Net.Http
        $handler = [Net.Http.HttpClientHandler]::new()
        $handler.AllowAutoRedirect = $false
        if ($selected.Mode -eq 'local') { $handler.UseProxy = $false }
        $client = [Net.Http.HttpClient]::new($handler)
        try {
            $client.Timeout = [TimeSpan]::FromSeconds(10)
            $client.MaxResponseContentBufferSize = 131072
            $client.DefaultRequestHeaders.TryAddWithoutValidation('Authorization', "Bearer $token") | Out-Null
            $response = $client.GetAsync($origin + $path).GetAwaiter().GetResult()
            $status = [int]$response.StatusCode
            $body = $response.Content.ReadAsStringAsync().GetAwaiter().GetResult()
        } catch { throw 'Agent request failed. Check the selected origin, network and TLS certificate.' }
        finally { $client.Dispose() }
    }
}
if ($status -notmatch '^\d{3}$') { throw 'Missing Agent HTTP status.' }
if ($status -ne 200) { throw "Agent capabilities returned HTTP $status. Check the origin and execution token." }
try {
    $caps = ConvertFrom-Json -InputObject $body -ErrorAction Stop
    if ($caps.protocol -cne 'capture-execution-v1' -or $caps.supportsVendorSources -isnot [bool] -or
        !$caps.supportsVendorSources -or $caps.vendors -isnot [array] -or !$caps.vendors.Count) {
        throw 'Invalid capabilities.'
    }
} catch { throw 'Agent capabilities must support capture-execution-v1, vendor sources and a non-empty vendor list.' }
Write-Host "Agent execution check passed ($($selected.Mode), $($caps.vendors.Count) vendors)."
