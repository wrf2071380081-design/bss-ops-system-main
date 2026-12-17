[CmdletBinding()]
param(
    [ValidatePattern('^[a-z][a-z0-9-]{1,34}$')][string]$Instance = 'bss-local',
    [switch]$Build,
    [switch]$Pairing
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/stack.ps1"
Invoke-LocalBssStack -Instance $Instance -Build:$Build -Pairing:$Pairing
