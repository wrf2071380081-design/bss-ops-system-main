$ErrorActionPreference='Stop'
$root = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$dir = Join-Path $root ("capture-enroll-" + [guid]::NewGuid())
$null = New-Item -ItemType Directory -Path $dir
$entry = Join-Path $dir 'enroll-shared.ps1'
$file = Join-Path $dir '.env'
$origin = 'https://shared.test.invalid:8443'
$template = Join-Path $dir '.env.example'
function Assert-Pairing([bool]$Condition,[string]$Message) {
    if (!$Condition) { throw $Message }
}
try {
    Copy-Item -LiteralPath "$PSScriptRoot/profile.ps1" -Destination $dir
    $source = [IO.File]::ReadAllText("$PSScriptRoot/enroll-shared.ps1")
    # Substitute the transport in a temporary copy. Keep both credential and filesystem logic intact.
    $mock = @'
function Invoke-CaptureRegistrationRequest([string]$Route,[string]$Scheme,[string]$Credential) {
    if ($origin -ne 'https://shared.test.invalid:8443') { throw 'Bad origin' }
    if ($Route -eq 'enroll') {
        if ($Scheme -ne 'Pair' -or $Credential -cnotmatch '^[a-f0-9]{64}$') { throw 'Bad proof' }
        if (!$code) {
            $state.Proof=$Credential
            $state.Calls++
            return @{Status=202; Data=@{code='AABBCCDDEEFF';approvalUrl='https://test.invalid/employee/capture-pair'}}
        }
        if ($Credential -ne $state.Proof) { throw 'Proof changed' }
        return @{Status=200; Data=@{token=$state.Token}}
    }
    if ($Credential -ne $state.Token -or $Scheme -ne 'Bearer') { throw 'Bad token' }
    return @{Status=200; Data=@{protocol=$state.Protocol;supportsVendorSources=$true;vendors=@('test')}}
}
'@
    $start = $source.IndexOf('function Invoke-CaptureRegistrationRequest')
    $end = $source.IndexOf('Add-Type -AssemblyName System.Net.Http')
    $source = $source.Substring(0,$start) + $mock + [Environment]::NewLine + $source.Substring($end)
    [IO.File]::WriteAllText($entry,$source.Replace('Start-Sleep -Seconds 3',''))
    $state = @{Calls=0;Token=('dev.2.' + 'b'*32 + '.2100000000.' + 'c'*64);Protocol='capture-execution-v1'}
    [IO.File]::WriteAllText($template,"MODEL_BSS_AGENT_WEB_ORIGIN=$origin")
    [IO.File]::WriteAllText("$file.local",'local')
    & $entry
    Assert-Pairing ($state.Calls -eq 0 -and !(Test-Path $file)) 'Local pairing did not win.'
    Remove-Item -LiteralPath "$file.local"
    & $entry
    $paired=[IO.File]::ReadAllText($file)
    Assert-Pairing ($paired.Contains($state.Token) -and $state.Calls -eq 1) 'Invalid shared file.'
    & $entry
    Assert-Pairing ($state.Calls -eq 1) 'Valid token replaced.'
    $expired=$paired.Replace('2100000000','1000000000')
    [IO.File]::WriteAllText($file,$expired)
    $state.Protocol='bad'
    try { & $entry; throw 'Bad protocol accepted.' } catch { if ($_.Exception.Message -ne 'Incompatible Agent.') { throw } }
    Assert-Pairing ([IO.File]::ReadAllText($file) -ceq $expired) 'Original file was damaged.'
    $state.Protocol='capture-execution-v1'
    & $entry
    Assert-Pairing ([IO.File]::ReadAllText($file) -ceq $paired) 'Renewal failed.'
    [IO.File]::WriteAllText($file,$paired.Replace($state.Token,('x'*64)))
    & $entry
    Assert-Pairing ($state.Calls -eq 3) 'Manual credentials overwritten.'
    Remove-Item -LiteralPath $file
    [IO.File]::WriteAllText($template,'MODEL_BSS_AGENT_WEB_ORIGIN=http://shared.test.invalid')
    try { & $entry; throw 'HTTP accepted.' } catch { if ($_.Exception.Message -notlike '*team HTTPS origin*') { throw } }
    Write-Host 'Shared Agent enrollment tests passed.'
} finally {
    if ([IO.Path]::GetDirectoryName($dir) -eq $root.TrimEnd('\','/') -and
        [IO.Path]::GetFileName($dir) -match '^capture-enroll-[a-f0-9-]{36}$') {
        Remove-Item -LiteralPath $dir -Recurse -Force
    }
}
