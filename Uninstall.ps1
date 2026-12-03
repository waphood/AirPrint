param([switch]$Confirmed)

$ErrorActionPreference = 'Stop'
$root = Join-Path $env:LOCALAPPDATA 'AirPrintBridge'
$hostExe = Join-Path $root 'AirPrintBridge.exe'
$lock = $null
$taskName = 'AirPrint Bridge Update'
$settings = 'HKCU:\Software\AirPrintBridge'
$run = 'Software\Microsoft\Windows\CurrentVersion\Run'

try {
    if ($PSScriptRoot -eq $root -or $PSScriptRoot.StartsWith($root + '\', [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Запустите удаление из распакованного архива.'
    }
    Write-Host 'Удаление AirPrint Bridge: хост, клиент и их настройки.'
    if ($Confirmed) {
        try { [Console]::OutputEncoding = [Text.Encoding]::UTF8 } catch {}
    } elseif ((Read-Host 'Введите 1 для удаления или нажмите Enter для отмены') -ne '1') { return }

    if (Get-Process -Name AirPrintBridge,AirPrintClient -ErrorAction SilentlyContinue) {
        throw 'Закройте окно клиента и выберите «Выход» в трее хоста. Затем запустите удаление ещё раз.'
    }
    $hasHost = (Test-Path -LiteralPath $hostExe) -or
        ($null -ne [Microsoft.Win32.Registry]::GetValue('HKEY_CURRENT_USER\Software\AirPrintBridge', 'Initialized', $null)) -or
        ($null -ne [Microsoft.Win32.Registry]::GetValue(('HKEY_CURRENT_USER\' + $run), 'AirPrintBridge', $null))

    $task = Get-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue
    $ownTask = $false
    if ($task) {
        $updater = Join-Path $root 'Update.ps1'
        $ownTask = [bool]($task.Actions | Where-Object { $_.Arguments -and $_.Arguments.Contains('"' + $updater + '"') })
        if ($ownTask) {
            Disable-ScheduledTask -InputObject $task | Out-Null
            Stop-ScheduledTask -InputObject $task
        }
    }

    if (Test-Path -LiteralPath $root) {
        $lockPath = Join-Path $root 'update.lock'
        $deadline = [DateTime]::UtcNow.AddSeconds(12)
        do {
            try {
                $lock = [IO.File]::Open($lockPath, 'OpenOrCreate', 'ReadWrite', 'None')
            } catch [IO.IOException] {
                if ([DateTime]::UtcNow -ge $deadline) {
                    throw 'Не удалось освободить файлы AirPrint Bridge. Перезагрузите ПК и снова запустите удаление.'
                }
                Start-Sleep -Milliseconds 250
            }
        } until ($lock)
    }
    if ($ownTask) {
        Unregister-ScheduledTask -TaskName $taskName -TaskPath '\' -Confirm:$false
    }

    if ($hasHost) {
        $quotedExe = "'" + $hostExe.Replace("'", "''") + "'"
        $firewall = @"
`$ErrorActionPreference = 'Stop'
try {
    foreach (`$name in 'AirPrintBridge-IPP', 'AirPrintBridge-mDNS') {
        `$rule = Get-NetFirewallRule -Name `$name -ErrorAction SilentlyContinue
        if (`$rule) {
            `$filter = `$rule | Get-NetFirewallApplicationFilter
            if (`$filter.Program -eq $quotedExe) { `$rule | Remove-NetFirewallRule }
        }
    }
    exit 0
} catch {
    Write-Host `$_.Exception.Message
    exit 1
}
"@
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($firewall))
        Write-Host 'Подтвердите запрос Windows для удаления правил брандмауэра хоста.'
        $admin = Start-Process -FilePath 'powershell.exe' -ArgumentList @('-NoProfile','-WindowStyle','Hidden','-EncodedCommand',$encoded) -Verb RunAs -Wait -PassThru
        if ($admin.ExitCode -ne 0) { throw 'Не удалось удалить правила брандмауэра.' }
    }

    $runKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($run, $true)
    if ($runKey) {
        try { $runKey.DeleteValue('AirPrintBridge', $false) } finally { $runKey.Dispose() }
    }
    if (Test-Path -LiteralPath $settings) { Remove-Item -LiteralPath $settings -Recurse -Force }
    $associations = 'HKCU:\Software\Classes\SystemFileAssociations'
    foreach ($extension in 'pdf','png','jpg','jpeg','doc','docx','odt','rtf','xls','xlsx','ods','csv','ppt','pptx','odp','txt') {
        $verb = Join-Path $associations ".$extension\shell\AirPrintBridge"
        if (Test-Path -LiteralPath $verb) { Remove-Item -LiteralPath $verb -Recurse -Force }
    }
    $programs = [Environment]::GetFolderPath('Programs')
    foreach ($name in 'AirPrint Bridge.lnk', 'AirPrint Client.lnk') {
        $shortcut = Join-Path $programs $name
        if (Test-Path -LiteralPath $shortcut) { Remove-Item -LiteralPath $shortcut -Force }
    }

    $desktop = [Environment]::GetFolderPath('DesktopDirectory')
    if ($desktop) {
        $shortcut = Join-Path $desktop 'AirPrint Client.lnk'
        if (Test-Path -LiteralPath $shortcut) { Remove-Item -LiteralPath $shortcut -Force }
    }

    $temp = [IO.Path]::GetTempPath()
    Get-ChildItem -LiteralPath $temp -Directory -Filter 'AirPrintClient-*' | Where-Object { $_.Name -match '^AirPrintClient-\d+$' } | Remove-Item -Recurse -Force
    $icon = Join-Path $temp 'systray_temp_icon_250eaa7ab262a58ea018abb1a6231d4f'
    if (Test-Path -LiteralPath $icon) { Remove-Item -LiteralPath $icon -Force }
    if ($lock) { $lock.Dispose(); $lock = $null }
    if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Recurse -Force }
    Write-Host 'AirPrint Bridge удалён. Скачанный архив и его распакованную копию можно удалить отдельно.'
} catch {
    if ($env:AIRPRINT_SETUP_ERROR_FILE) {
        [IO.File]::WriteAllText($env:AIRPRINT_SETUP_ERROR_FILE, $_.Exception.Message, [Text.Encoding]::UTF8)
    }
    Write-Host $_.Exception.Message -ForegroundColor Red
    exit 1
} finally {
    if ($lock) { $lock.Dispose() }
}
