# Dot-source from the local launchers. Never return credentials in profile metadata.
function Read-CaptureSettings {
    param([string]$Path, [ValidateSet('local','shared','catalog')][string]$Mode)
    $ErrorActionPreference = 'Stop'
    $file = Get-Item -LiteralPath $Path -Force
    if ($file.PSIsContainer -or $file.LinkType) { throw "Expected a regular file at $Path." }
    $invalid = "Invalid $Path. Check the origin and dedicated tokens in deploy/model-capture/README.md."
    $keys = if ($Mode -eq 'catalog') { @('MODEL_BSS_AGENT_CATALOG_TOKEN') }
            else { @('MODEL_BSS_AGENT_WEB_ORIGIN', 'MODEL_BSS_AGENT_EXECUTION_TOKEN') }
    $settings = @{}
    foreach ($line in [IO.File]::ReadAllLines($file.FullName)) {
        if (!$line -or $line.StartsWith('#')) { continue }
        $key, $value = $line -split '=', 2
        if ($keys -cnotcontains $key -or $settings.ContainsKey($key)) { throw $invalid }
        if ($key -eq 'MODEL_BSS_AGENT_WEB_ORIGIN') {
            if ($Mode -eq 'local' -and $value -cne 'http://127.0.0.1:3080') { throw $invalid }
            if ($Mode -eq 'shared' -and ($value -cnotmatch '^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$' -or
                ![Uri]::IsWellFormedUriString($value, [UriKind]::Absolute) -or ([Uri]$value).Port -lt 1)) { throw $invalid }
        } elseif ($value -cnotmatch '^[!-~]{32,480}$' -or $value -match '[$''"]') {
            # Compose interpolates dollars and interprets quotes in unquoted env files.
            throw $invalid
        }
        $settings[$key] = $value
    }
    if ($settings.Count -ne @($keys).Count) { throw $invalid }
    return $settings
}

function Get-ModelCaptureProfile {
    param([string]$ConfigDir = $PSScriptRoot)
    $ErrorActionPreference = 'Stop'
    $dir = (Resolve-Path -LiteralPath $ConfigDir).Path
    $localFile = Join-Path $dir '.env.local'
    $sharedFile = Join-Path $dir '.env'
    $catalogFile = Join-Path $dir '.catalog-business.env'
    $yaml = Join-Path $dir '../../model-pricing-backend/configs/config.yaml'
    $result = [pscustomobject]@{Mode='disabled'; EnvFile=$null; CatalogFile=$null; OverlayFile=$null}
    if (Test-Path -LiteralPath $localFile) {
        $local = Read-CaptureSettings $localFile local
        $result.Mode = 'local'
        $result.EnvFile = $localFile
        $result.OverlayFile = Join-Path $dir 'compose.internal.yaml'
        if (Test-Path -LiteralPath $catalogFile) {
            $catalog = Read-CaptureSettings $catalogFile catalog
            if ($catalog.MODEL_BSS_AGENT_CATALOG_TOKEN -ceq $local.MODEL_BSS_AGENT_EXECUTION_TOKEN) {
                throw 'Use independent execution and catalog tokens.'
            }
            $result.CatalogFile = $catalogFile
        }
    } elseif (Test-Path -LiteralPath $sharedFile) {
        $null = Read-CaptureSettings $sharedFile shared
        $result.Mode = 'shared'
        $result.EnvFile = $sharedFile
        $result.OverlayFile = Join-Path $dir 'compose.shared-test.yaml'
    } elseif (Test-Path -LiteralPath $yaml -PathType Leaf) {
        if ((Get-Item -LiteralPath $yaml -Force).LinkType) { throw 'Expected a regular private config.yaml.' }
        # Let the API decode the optional YAML section. Keep it out of Compose interpolation.
        $result.Mode = 'config'
        $result.OverlayFile = Join-Path $dir 'compose.config.yaml'
    }
    return $result
}
