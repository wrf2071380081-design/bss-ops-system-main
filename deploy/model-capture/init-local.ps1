param([string]$AgentRoot = (Join-Path $PSScriptRoot '../../../bss-ops-system-agent'))
$ErrorActionPreference = 'Stop'
$pairing = Join-Path $AgentRoot 'enterprise/agent-platform/deploy/local-pairing.ps1'
if (!(Test-Path -LiteralPath $pairing -PathType Leaf)) {
    throw 'Local Agent checkout not found. Pass -AgentRoot with the path to bss-ops-system-agent.'
}
. $pairing
Initialize-LocalPairing -BssRoot (Join-Path $PSScriptRoot '../..')
Write-Host 'Local BSS and Agent credentials match. Recreate affected containers to load any new files.'
