param(
    [Parameter(Mandatory=$true)]
    [string]$StatePath
)

$ErrorActionPreference = 'Stop'

function Fail([string]$Message) {
    Write-Host ("ERROR: " + $Message)
    exit 1
}

$currentSid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
if ($currentSid -notmatch '^S-1-\d+(-\d+)+$') {
    Fail ("Unexpected current Windows user SID: " + $currentSid)
}

if (-not (Test-Path -LiteralPath $StatePath)) {
    Fail ("State file not found: " + $StatePath)
}

try {
    $raw = [System.IO.File]::ReadAllText($StatePath)
} catch {
    Fail ("Failed to read state file: " + $_.Exception.Message)
}

try {
    $outer = $raw | ConvertFrom-Json
} catch {
    Fail ("State file is not valid JSON: " + $_.Exception.Message)
}

if ($null -eq $outer -or $outer -isnot [System.Management.Automation.PSCustomObject]) {
    Fail "State file JSON is not an object."
}

$sortedNames = @($outer.PSObject.Properties | ForEach-Object { $_.Name } | Sort-Object)
if ($sortedNames.Count -eq 3 -and $sortedNames[0] -eq 'data' -and $sortedNames[1] -eq 'key' -and $sortedNames[2] -eq 'nonce') {
    Write-Host "SEALED: The state file is TPM-sealed (keys: data, key, nonce)."
    Write-Host "Start portable mode once on this machine so tailscaled unseals it, quit portable mode,"
    Write-Host "then run: migrate-official.bat fix-owner"
    exit 2
}

$profileProp = $outer.PSObject.Properties['_profiles']
if ($null -eq $profileProp) {
    Write-Host "No _profiles entry found in the state file; nothing to normalize."
    exit 0
}

$utf8 = New-Object System.Text.UTF8Encoding($false)

try {
    $profilesJson = $utf8.GetString([Convert]::FromBase64String([string]$profileProp.Value))
} catch {
    Fail ("Failed to decode _profiles as base64 UTF-8: " + $_.Exception.Message)
}

try {
    $profilesObj = $profilesJson | ConvertFrom-Json
} catch {
    Fail ("Failed to parse _profiles JSON: " + $_.Exception.Message)
}

if ($null -eq $profilesObj) {
    Write-Host "No profiles found in _profiles; nothing to normalize."
    exit 0
}

$profileEntries = @($profilesObj.PSObject.Properties)
if ($profileEntries.Count -eq 0) {
    Write-Host "No profiles found in _profiles; nothing to normalize."
    exit 0
}

Write-Host ("Current Windows user SID: " + $currentSid)
Write-Host ("Profiles in portable state: " + $profileEntries.Count)

$profileKeys = @()
$matchingOwners = 0
foreach ($entry in $profileEntries) {
    $p = $entry.Value
    $owner = [string]$p.LocalUserID
    $match = ($owner -eq $currentSid)
    if ($match) { $matchingOwners++ }

    $name = [string]$p.Name
    $key = [string]$p.Key
    $controlURL = [string]$p.ControlURL
    $login = ""
    if ($null -ne $p.UserProfile) { $login = [string]$p.UserProfile.LoginName }
    $tailnet = ""
    if ($null -ne $p.NetworkProfile) { $tailnet = [string]$p.NetworkProfile.DomainName }
    if ($key -ne "") { $profileKeys += $key }

    $ownerDisplay = $owner
    if ($ownerDisplay -eq "") { $ownerDisplay = "<empty>" }
    Write-Host ("  - ID={0} Key={1} Name={2} Login={3} Tailnet={4} ControlURL={5} LocalUserID={6} match={7}" -f $entry.Name, $key, $name, $login, $tailnet, $controlURL, $ownerDisplay, $match)
}

if ($profileEntries.Count -eq 1) {
    Write-Host "NOTE: Only 1 profile was found in the state file."
    Write-Host "If the official Tailscale client has more identities, quit its tray app and re-run migrate-official.bat."
}

if ($matchingOwners -eq $profileEntries.Count) {
    Write-Host "All profiles already belong to the current Windows user; no owner rewrite needed."
} else {
    $pattern = '"LocalUserID"\s*:\s*"[^"]*"'
    $found = [regex]::Matches($profilesJson, $pattern)
    if ($found.Count -eq $profileEntries.Count) {
        $replacement = '"LocalUserID":"' + $currentSid + '"'
        $profilesJson = [regex]::Replace($profilesJson, $pattern, $replacement)
    } elseif ($found.Count -eq 0 -and $profilesJson.IndexOf('"LocalUserID"') -lt 0) {
        $ctlMatches = [regex]::Matches($profilesJson, '"ControlURL":')
        if ($ctlMatches.Count -ne $profileEntries.Count) {
            Fail ("Profiles are missing LocalUserID and have an unexpected format; refusing to modify state.")
        }
        $profilesJson = $profilesJson.Replace('"ControlURL":', '"LocalUserID":"' + $currentSid + '","ControlURL":')
    } else {
        Fail ("Expected " + $profileEntries.Count + " LocalUserID fields in _profiles but found " + $found.Count + "; refusing to modify state.")
    }

    try {
        $rewrittenProfiles = $profilesJson | ConvertFrom-Json
    } catch {
        Fail ("Rewritten _profiles JSON failed to parse: " + $_.Exception.Message)
    }

    $rewrittenMatches = 0
    foreach ($entry in @($rewrittenProfiles.PSObject.Properties)) {
        if ([string]$entry.Value.LocalUserID -eq $currentSid) { $rewrittenMatches++ }
    }
    if ($rewrittenMatches -ne $profileEntries.Count) {
        Fail "Internal verification of rewritten profile owners failed."
    }
    Write-Host ("Rewrote LocalUserID for {0} profile(s) to current user SID." -f $profileEntries.Count)
}

$currentKeyName = "_current/" + $currentSid
$existingCurrentTarget = $null
$sawCurrentKey = $false
$otherCurrent = @()
$newOuter = [ordered]@{}

foreach ($prop in $outer.PSObject.Properties) {
    if ($prop.Name -eq '_profiles') { continue }
    if ($prop.Name -like '_current/*') {
        $target = ""
        try {
            $target = $utf8.GetString([Convert]::FromBase64String([string]$prop.Value))
        } catch {
            $target = ""
        }
        if ($prop.Name -eq $currentKeyName) {
            $sawCurrentKey = $true
            $existingCurrentTarget = $target
        } else {
            $otherCurrent += [pscustomobject]@{
                KeyName = $prop.Name
                Target = $target
                RawValue = [string]$prop.Value
            }
        }
        continue
    }
    $newOuter[$prop.Name] = [string]$prop.Value
}

$validTargets = @{}
foreach ($k in $profileKeys) { $validTargets[$k] = $true }

$chosenTarget = $null
if ($sawCurrentKey -and $existingCurrentTarget -ne "" -and $validTargets.ContainsKey($existingCurrentTarget)) {
    $chosenTarget = $existingCurrentTarget
    Write-Host ("Keeping existing default mapping {0} -> {1}." -f $currentKeyName, $chosenTarget)
} else {
    $fallbackCandidates = @()
    foreach ($oc in $otherCurrent) {
        if ($oc.Target -ne "" -and $validTargets.ContainsKey($oc.Target)) {
            $fallbackCandidates += $oc
        }
    }
    if ($fallbackCandidates.Count -gt 0) {
        $chosen = $fallbackCandidates | Sort-Object KeyName | Select-Object -First 1
        $chosenTarget = $chosen.Target
        Write-Host ("Setting default mapping {0} -> {1} (from {2})." -f $currentKeyName, $chosenTarget, $chosen.KeyName)
    } elseif ($profileKeys.Count -gt 0) {
        $chosenTarget = @($profileKeys | Sort-Object)[0]
        Write-Host ("Setting default mapping {0} -> {1} (fallback)." -f $currentKeyName, $chosenTarget)
    } else {
        Write-Host "No valid profile key available for default mapping; leaving default unset."
    }
}

if ($chosenTarget -ne $null) {
    $newOuter[$currentKeyName] = [Convert]::ToBase64String($utf8.GetBytes($chosenTarget))
}

foreach ($oc in $otherCurrent) {
    if (-not $newOuter.Contains($oc.KeyName)) {
        $newOuter[$oc.KeyName] = $oc.RawValue
    }
}
$newOuter['_profiles'] = [Convert]::ToBase64String($utf8.GetBytes($profilesJson))

try {
    $newJson = ConvertTo-Json -InputObject $newOuter -Depth 5 -Compress
} catch {
    Fail ("Failed to serialize updated state: " + $_.Exception.Message)
}

$tmpPath = $StatePath + ".owner.tmp"
try {
    [System.IO.File]::WriteAllText($tmpPath, $newJson, $utf8)
} catch {
    Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
    Fail ("Failed to write temporary state file: " + $_.Exception.Message)
}

try {
    $null = [System.IO.File]::ReadAllText($tmpPath) | ConvertFrom-Json
} catch {
    Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
    Fail ("Temporary state file is not valid JSON: " + $_.Exception.Message)
}

try {
    Move-Item -LiteralPath $tmpPath -Destination $StatePath -Force
} catch {
    Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
    Fail ("Failed to replace state file: " + $_.Exception.Message)
}

Write-Host ("Normalized state file: {0} profile(s) now belong to {1}." -f $profileEntries.Count, $currentSid)
exit 0
