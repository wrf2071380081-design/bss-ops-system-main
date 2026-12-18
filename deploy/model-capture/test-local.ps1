param([string]$AgentRoot = (Join-Path $PSScriptRoot '../../../bss-ops-system-agent'))
$ErrorActionPreference = 'Stop'
$temp = Join-Path ([IO.Path]::GetTempPath()) "bss-capture-$([guid]::NewGuid())"
$config = Join-Path $temp 'deploy/model-capture'
$agent = Join-Path $AgentRoot 'enterprise/agent-platform/deploy'
$deploy = Join-Path $temp 'agent/enterprise/agent-platform/deploy'

function Assert-Result([bool]$Condition, [string]$Message) {
    if (!$Condition) { throw $Message }
}
function Assert-Refused([scriptblock]$Command, [string]$Expected) {
    try { & $Command } catch {
        Assert-Result ($_.Exception.Message -like "*$Expected*") "Unexpected error, expected $Expected."
        return
    }
    throw "Expected rejection for $Expected."
}
function Invoke-Pairing {
    & (Join-Path $config 'init-local.ps1') -AgentRoot (Join-Path $temp 'agent')
}

try {
    $null = New-Item -ItemType Directory -Path $config, $deploy
    # The default first launch must never start employee enrollment, even without a profile.
    $launcher = New-Item -ItemType Directory -Path "$temp/deploy/local"
    Copy-Item -LiteralPath "$PSScriptRoot/../local/init.ps1" -Destination $launcher
    Set-Content -LiteralPath "$launcher/stack.ps1" -Value 'function Assert-LocalBssHost {}'
    Set-Content -LiteralPath "$launcher/.env" -Value '# existing local DB'
    Set-Content -LiteralPath "$config/enroll-shared.ps1" -Value 'Set-Content "$PSScriptRoot/unexpected-pair" yes'
    Set-Content -LiteralPath "$launcher/start.ps1" -Value 'Set-Content "$PSScriptRoot/started" yes'
    & "$launcher/init.ps1"
    Assert-Result ((Test-Path "$launcher/started") -and !(Test-Path "$config/unexpected-pair")) 'Startup must not request pairing.'
    foreach ($name in 'profile.ps1','init-local.ps1','check-connection.ps1') {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $config
    }
    Copy-Item -LiteralPath (Join-Path $agent 'local-pairing.ps1') -Destination $deploy
    Copy-Item -LiteralPath (Join-Path $agent 'local-database.ps1') -Destination $deploy
    . (Join-Path $config 'profile.ps1')
    $local = Join-Path $config '.env.local'
    $catalog = Join-Path $config '.catalog-business.env'
    $shared = Join-Path $config '.env'
    $clients = Join-Path $deploy '.capture-execution.env'
    $business = Join-Path $deploy '.catalog-business.env'
    $check = Join-Path $config 'check-connection.ps1'
    Assert-Result ((Get-ModelCaptureProfile).Mode -eq 'disabled') 'Missing profile should disable capture.'
    & $check
    $yamlDir = New-Item -ItemType Directory -Path "$temp/model-pricing-backend/configs" -Force
    Set-Content -LiteralPath "$yamlDir/config.yaml" -Value 'bss_agent: {enable: false}'
    $yamlProfile = Get-ModelCaptureProfile
    Assert-Result ($yamlProfile.Mode -eq 'config' -and !$yamlProfile.EnvFile -and $yamlProfile.OverlayFile.EndsWith('compose.config.yaml')) 'Private YAML must not be interpreted as an env file.'
    $testToken = 'x' * 48
    [IO.File]::WriteAllText($shared, "MODEL_BSS_AGENT_WEB_ORIGIN=https://agent.invalid:8443`nMODEL_BSS_AGENT_EXECUTION_TOKEN=$testToken")
    Assert-Result ((Get-ModelCaptureProfile).Mode -eq 'shared') 'Expected shared profile.'
    Invoke-Pairing
    $selection = Get-ModelCaptureProfile
    Assert-Result ($selection.Mode -eq 'local' -and $selection.CatalogFile -eq $catalog) 'Expected paired local profile.'
    $execToken = (Read-CaptureSettings $local local).MODEL_BSS_AGENT_EXECUTION_TOKEN
    $catalogToken = (Read-CaptureSettings $catalog catalog).MODEL_BSS_AGENT_CATALOG_TOKEN
    Assert-Result ($execToken -cmatch '^[0-9a-f]{64}$' -and $catalogToken -cmatch '^[0-9a-f]{64}$' -and
        $catalogToken -cne $execToken) 'Expected two independent random tokens.'
    $files = @($local, $catalog, $clients, $business, $shared)
    $before = (Get-FileHash -LiteralPath $files).Hash -join ','
    Invoke-Pairing
    Assert-Result ($before -ceq ((Get-FileHash -LiteralPath $files).Hash -join ',')) 'Re-running changed configuration.'

    # Simulate docker exec without ever contacting a Docker daemon.
    $mockShellExit = 0
    $mockAPIExit = 0
    $mockCalls = @{ API = 0 }
    function docker {
        $scriptText = $input -join "`n"
        Assert-Result (!(($scriptText + $args) -match "$execToken|$catalogToken")) 'Credentials escaped the container.'
        if (($args -join ' ') -eq 'exec fake-api /app/server --check-capture') {
            $mockCalls.API++
            $global:LASTEXITCODE = $mockAPIExit
            return
        }
        Assert-Result (($args -join ' ') -like 'exec -i fake-api *') 'Unexpected docker invocation.'
        $global:LASTEXITCODE = $mockShellExit
        $mockResponse
    }
    $mockResponse = @('{"protocol":"capture-execution-v1","supportsVendorSources":true,"vendors":[{"id":"demo"}]}', '200')
    & $check -ContainerId fake-api
    $mockResponse = @($execToken,'401')
    Assert-Refused { & $check -ContainerId fake-api } 'HTTP 401'
    $mockResponse = @('{}','200')
    Assert-Refused { & $check -ContainerId fake-api } 'capture-execution-v1'
    $mockShellExit = 42
    Assert-Refused { & $check -ContainerId fake-api } 'does not match'
    Assert-Result ($mockCalls.API -eq 0) 'A mismatched profile must never call the API.'
    $mockShellExit = 43
    & $check -ContainerId fake-api
    Assert-Result ($mockCalls.API -eq 1) 'Missing curl should use the built-in API check.'
    $mockAPIExit = 1
    Assert-Refused { & $check -ContainerId fake-api } 'capabilities check failed'
    $mockShellExit = 0
    $mockAPIExit = 0

    Remove-Item -LiteralPath $local,$catalog
    [IO.File]::WriteAllText($catalog, 'invalid')
    $selection = Get-ModelCaptureProfile
    Assert-Result ($selection.Mode -eq 'shared' -and !$selection.CatalogFile) 'Shared mode loaded local catalog.'
    Remove-Item -LiteralPath $catalog
    Invoke-Pairing
    Assert-Result ($before -ceq ((Get-FileHash -LiteralPath $files).Hash -join ',')) 'Agent credentials were not retained.'
    Remove-Item -LiteralPath $clients,$business
    Invoke-Pairing
    Assert-Result ($before -ceq ((Get-FileHash -LiteralPath $files).Hash -join ',')) 'BSS credentials were not retained.'

    [IO.File]::WriteAllText($clients, "BSS_AGENT_EXECUTION_CLIENTS='{`"existing-id`":`"$execToken`",`"other`":`"$testToken`"}'")
    $before = (Get-FileHash -LiteralPath $clients).Hash
    Invoke-Pairing
    Assert-Result ($before -ceq (Get-FileHash -LiteralPath $clients).Hash) 'Existing client map changed.'
    [IO.File]::WriteAllText($business, "BSS_AGENT_CATALOG_BUSINESS_TOKEN=$testToken")
    Assert-Refused { Invoke-Pairing } 'catalog tokens differ'
    [IO.File]::WriteAllText($business, "BSS_AGENT_CATALOG_BUSINESS_TOKEN=$catalogToken")
    [IO.File]::WriteAllText((Join-Path $deploy '.agent.env'), "BSS_AGENT_CONTROL_TOKEN=$execToken")
    Assert-Refused { Invoke-Pairing } 'conflicting execution'
    Remove-Item -LiteralPath (Join-Path $deploy '.agent.env')

    Remove-Item -LiteralPath $catalog
    [IO.File]::WriteAllText($clients, "BSS_AGENT_EXECUTION_CLIENTS='{`"local-bss`":`"$testToken`"}'")
    Assert-Refused { Invoke-Pairing } 'do not match'
    Assert-Result (!(Test-Path -LiteralPath $catalog)) 'Conflict caused partial writes.'
    [IO.File]::WriteAllText($clients, "BSS_AGENT_EXECUTION_CLIENTS='{`"local-bss`":`"$catalogToken`"}'")
    Assert-Refused { Invoke-Pairing } 'conflicting execution'
    [IO.File]::WriteAllText($catalog, "MODEL_BSS_AGENT_CATALOG_TOKEN=$execToken")
    Assert-Refused { Get-ModelCaptureProfile } 'independent'
    [IO.File]::WriteAllText($local, 'MODEL_BSS_AGENT_WEB_ORIGIN=http://127.0.0.1:3080')
    Assert-Refused { Get-ModelCaptureProfile } 'Invalid'
    Remove-Item -LiteralPath $local
    [IO.File]::WriteAllText($shared, "MODEL_BSS_AGENT_WEB_ORIGIN=http://agent.invalid`nMODEL_BSS_AGENT_EXECUTION_TOKEN=$testToken")
    Assert-Refused { Get-ModelCaptureProfile } 'Invalid'
    Write-Host 'Local model capture configuration tests passed.'
} finally {
    $root = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
    if ([IO.Path]::GetDirectoryName($temp) -eq $root.TrimEnd('\','/') -and
        [IO.Path]::GetFileName($temp) -match '^bss-capture-[a-f0-9-]{36}$' -and (Test-Path -LiteralPath $temp)) {
        Remove-Item -LiteralPath $temp -Recurse -Force
    }
}
