. "$PSScriptRoot/../model-capture/profile.ps1"

function Assert-LocalBssHost([string]$Instance) {
    if ($Instance -ceq 'bss' -or $Instance -cnotmatch '^[a-z][a-z0-9-]{1,34}$') { throw 'Use a separate lowercase local project name.' }
    $endpoint = docker context inspect --format '{{.Endpoints.docker.Host}}'
    if ($LASTEXITCODE -or $endpoint -notmatch '^(npipe|unix)://' -or
        ($env:DOCKER_HOST -and $env:DOCKER_HOST -notmatch '^(npipe|unix)://')) {
        throw 'Select a local Docker Desktop or Unix socket context.'
    }
    $previous = docker ps -a --filter "label=com.docker.compose.project=$Instance-main" --format '{{.Names}}'
    if ($LASTEXITCODE) { throw 'Docker daemon unavailable.' }
    if ($previous -and !(Test-Path -LiteralPath "$PSScriptRoot/.env")) { throw 'This project already exists. Restore its private deploy/local/.env.' }
}

function Initialize-BssLink([string]$Instance,[switch]$CheckOnly) {
    $link = if ($Instance -eq 'bss-local') { 'bss-agent-link' } else { "$Instance-link" }
    $names = docker network ls --format '{{.Name}}'
    if ($LASTEXITCODE) { throw 'Cannot inspect local networks.' }
    if ($names -notcontains $link) {
        if ($CheckOnly) { throw "Missing local network $link." }
        docker network create $link | Out-Null
        if ($LASTEXITCODE) { throw 'Cannot create the local BSS network.' }
    }
    $members = docker ps -a --filter "network=$link" --format '{{.Names}}'
    if ($LASTEXITCODE -or ($members -and ($members -cnotmatch "^$Instance-(main-api|agent-agent|agent-web)-[0-9]+$"))) {
        throw "Another stack uses $link. Use a separate -Instance and local ports."
    }
    return $link
}

function Invoke-LocalBssStack([string]$Instance,[switch]$Build,[switch]$Stop,[switch]$Pairing) {
    Assert-LocalBssHost $Instance
    $file = "$PSScriptRoot/.env"
    if (!(Test-Path -LiteralPath $file -PathType Leaf)) { throw 'Run deploy/local/init.ps1 first.' }
    $saved = @{}
    Push-Location -LiteralPath $PSScriptRoot
    try {
        foreach ($key in 'BSS_DB_PASSWORD','BSS_DB_PORT','BSS_API_PORT','BSS_WEB_PORT','MODEL_BSS_AGENT_WEB_ORIGIN',
            'MODEL_BSS_AGENT_EXECUTION_TOKEN','MODEL_BSS_AGENT_CATALOG_TOKEN','LOCAL_AGENT_LINK') {
            $saved[$key] = [Environment]::GetEnvironmentVariable($key)
            Remove-Item -LiteralPath "Env:$key" -ErrorAction SilentlyContinue
        }
        $opts = @('-p',"$Instance-main",'--env-file',$file)
        if ($Stop) {
            docker compose @opts -f compose.yaml stop
            if ($LASTEXITCODE) { throw 'BSS stop failed.' }
            return
        }
        $selected = Get-ModelCaptureProfile
        Write-Host "Model capture profile = $($selected.Mode)"
        foreach ($path in $selected.EnvFile,$selected.CatalogFile) {
            if ($path) { $opts += @('--env-file',$path) }
        }
        $opts += @('-f','compose.yaml')
        if ($selected.OverlayFile) { $opts += @('-f',$selected.OverlayFile) }
        $testCA = Join-Path $PSScriptRoot '../model-capture/test-agent-ca.pem'
        if ($selected.Mode -eq 'shared' -and (Test-Path -LiteralPath $testCA -PathType Leaf)) {
            $certificate = Get-Item -LiteralPath $testCA -Force
            if ($certificate.LinkType -or $certificate.Length -gt 131072 -or
                [IO.File]::ReadAllText($certificate.FullName) -cnotmatch '\A(\s*-----BEGIN CERTIFICATE-----[a-zA-Z0-9+/=\s]+-----END CERTIFICATE-----\s*)+\z') {
                throw 'Use only trusted public CA certificates in test-agent-ca.pem.'
            }
            $opts += @('-f','compose.shared-ca.yaml')
        }
        if ($selected.Mode -eq 'local') {
            $env:LOCAL_AGENT_LINK = Initialize-BssLink $Instance
            $opts += @('-f','compose.link.yaml')
        }
        docker compose @opts config --quiet
        if ($LASTEXITCODE) { throw 'Invalid local Compose configuration.' }
        docker compose @opts up -d --no-recreate --wait --wait-timeout 240 db
        if ($LASTEXITCODE) { throw 'PostgreSQL did not start. Check db logs and restore the original configuration.' }
        docker compose @opts run --rm --no-deps migrate
        if ($LASTEXITCODE) { throw 'Database baseline check failed. Review the migration records before upgrading.' }
        if ($Build) {
            docker compose @opts build api web
            if ($LASTEXITCODE) { throw 'BSS build failed.' }
        }
        docker compose @opts up -d --no-deps --wait --wait-timeout 180 api
        if ($LASTEXITCODE) { throw 'BSS API startup failed.' }
        docker compose @opts up -d --no-deps --wait --wait-timeout 120 web
        if ($LASTEXITCODE) { throw 'BSS web startup failed.' }
        $binding = docker compose @opts port web 80
        Write-Host "BSS http://$binding/"
        if ($Pairing -and $selected.Mode -eq 'local') {
            Write-Host 'The paired launcher will check the connection after Agent Web starts.'
        } elseif ($selected.Mode -eq 'config') {
            Write-Host 'Optional bss_agent settings loaded at API startup. No employee pairing required.'
        } elseif ($selected.Mode -ne 'disabled') {
            $api = docker compose @opts ps -q api
            if (!$api -or $LASTEXITCODE) { throw 'Missing BSS API container.' }
            try { & "$PSScriptRoot/../model-capture/check-connection.ps1" -ContainerId $api }
            catch { Write-Warning "BSS is running. Agent connection failed. $($_.Exception.Message)" }
        } else { Write-Host 'Agent is not configured. BSS is running without model capture.' }
    } finally {
        foreach ($key in $saved.Keys) {
            if ($null -eq $saved[$key]) { Remove-Item -LiteralPath "Env:$key" -ErrorAction SilentlyContinue }
            else { [Environment]::SetEnvironmentVariable($key,$saved[$key]) }
        }
        Pop-Location
    }
}
