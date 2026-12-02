$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$marker = Join-Path $root 'update.request'
$client = Join-Path $root 'AirPrintClient.exe'
$hostExe = Join-Path $root 'AirPrintBridge.exe'
$versionFile = Join-Path $root 'VERSION'
$assetName = 'AirPrintBridge-Host-Client-Windows-x64.zip'
$stage = $null
$requested = $false
$restart = $false
$lock = $null

function Find-InstalledProcess([string]$Path) {
    $name = [IO.Path]::GetFileNameWithoutExtension($Path)
    Get-Process -Name $name -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $Path }
}

try {
    try {
        $lock = [IO.File]::Open((Join-Path $root 'update.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
    } catch [IO.IOException] {
        return
    }

    # Older installs also had a repeating trigger. Keep their original logon trigger.
    $task = Get-ScheduledTask -TaskName 'AirPrint Bridge Update' -TaskPath '\' -ErrorAction SilentlyContinue
    if ($task) {
        $scriptPath = Join-Path $root 'Update.ps1'
        $ownAction = $task.Actions | Where-Object { $_.Arguments -and $_.Arguments.Contains('"' + $scriptPath + '"') }
        $logonTriggers = @($task.Triggers | Where-Object { $_.CimClass.CimClassName -eq 'MSFT_TaskLogonTrigger' })
        if ($ownAction -and $logonTriggers.Count -eq 1 -and @($task.Triggers).Count -gt 1) {
            Set-ScheduledTask -TaskName $task.TaskName -TaskPath $task.TaskPath -Trigger $logonTriggers | Out-Null
            return
        }
    }

    # Recover a marker left by an interrupted updater instance.
    Remove-Item -LiteralPath $marker -Force -ErrorAction SilentlyContinue
    if (Find-InstalledProcess $client) { return }
    $installed = (Get-Content -LiteralPath $versionFile -Raw).Trim()
    if ($installed -notmatch '^\d+\.\d+\.\d+$') { throw 'Invalid installed version.' }
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    $release = Invoke-RestMethod -Uri 'https://api.github.com/repos/waphood/AirPrint/releases/latest' -TimeoutSec 30
    if ($release.draft -or $release.prerelease -or $release.tag_name -notmatch '^v(\d+\.\d+\.\d+)$') { return }
    $next = $Matches[1]
    if ([version]$next -le [version]$installed) { return }

    $asset = $release.assets | Where-Object { $_.name -eq $assetName } | Select-Object -First 1
    $url = 'https://github.com/waphood/AirPrint/releases/download/' + $release.tag_name + '/' + $assetName
    if (!$asset -or $asset.state -ne 'uploaded' -or $asset.browser_download_url -cne $url -or
        $asset.digest -notmatch '^sha256:([a-fA-F0-9]{64})$' -or
        $asset.size -lt 1 -or $asset.size -gt 67108864) {
        throw 'The latest release does not provide a valid Windows update archive and digest.'
    }
    $expectedHash = $Matches[1]
    $stage = Join-Path $root ('update-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $stage | Out-Null
    $archive = Join-Path $stage $assetName
    Invoke-WebRequest -UseBasicParsing -Uri $url -TimeoutSec 120 -OutFile $archive
    if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne $expectedHash) {
        throw 'The downloaded archive failed the GitHub SHA-256 check.'
    }
    $payload = Join-Path $stage 'payload'
    Expand-Archive -LiteralPath $archive -DestinationPath $payload
    if ((Get-Content -LiteralPath (Join-Path $payload 'VERSION') -Raw).Trim() -ne $next) {
        throw 'The package version does not match the release.'
    }
    $files = @('Update.ps1')
    if (Test-Path -LiteralPath $client) { $files += 'AirPrintClient.exe' }
    if (Test-Path -LiteralPath $hostExe) { $files += 'AirPrintBridge.exe' }
    if ($files.Count -eq 1) { return }
    $files += 'VERSION'
    foreach ($file in $files) {
        $candidate = Join-Path $payload $file
        if (!(Test-Path -LiteralPath $candidate -PathType Leaf) -or (Get-Item -LiteralPath $candidate).Length -lt 1) {
            throw ('Missing update file: ' + $file)
        }
    }

    if (Find-InstalledProcess $client) { return }
    New-Item -ItemType File -Path $marker -Force | Out-Null
    $requested = $true
    if (Find-InstalledProcess $client) { return }
    $restart = [bool](Find-InstalledProcess $hostExe)
    $deadline = (Get-Date).AddMinutes(6)
    while (Find-InstalledProcess $hostExe) {
        if ((Get-Date) -ge $deadline) { throw 'Host did not finish in time. The update will be retried.' }
        Start-Sleep -Seconds 2
    }

    $changed = @()
    try {
        foreach ($file in $files) {
            $destination = Join-Path $root $file
            $backup = Join-Path $stage ($file + '.bak')
            [IO.File]::Replace((Join-Path $payload $file), $destination, $backup)
            $changed += $file
        }
    } catch {
        foreach ($file in $changed) {
            [IO.File]::Replace((Join-Path $stage ($file + '.bak')), (Join-Path $root $file), (Join-Path $stage ($file + '.failed')))
        }
        throw
    }
} catch {
    Add-Content -LiteralPath (Join-Path $root 'update.log') -Value ((Get-Date -Format s) + ' ' + $_.Exception.Message)
} finally {
    if ($requested) { Remove-Item -LiteralPath $marker -Force -ErrorAction SilentlyContinue }
    if ($restart -and !(Find-InstalledProcess $hostExe)) {
        Start-Process -FilePath $hostExe -WorkingDirectory $root
    }
    if ($stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
    if ($lock) { $lock.Dispose() }
}
