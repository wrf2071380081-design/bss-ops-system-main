[CmdletBinding()]
param([ValidatePattern('^[a-z][a-z0-9-]{1,34}$')][string]$Instance = 'bss-local')
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/stack.ps1"
Invoke-LocalBssStack -Instance $Instance -Stop
