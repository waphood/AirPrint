param([ValidateSet("1","2","3")][string]$Role)

$ErrorActionPreference = 'Stop'

try {
    if (-not [Environment]::Is64BitOperatingSystem) {
        throw 'This package requires 64-bit Windows.'
    }
    $graphical = [bool]$Role
    if (!$Role) {
        Write-Host '1. Клиент    2. Хост с принтером    3. Оба компонента'
        $Role = Read-Host 'Выберите 1, 2 или 3'
    } else {
        try { [Console]::OutputEncoding = [Text.Encoding]::UTF8 } catch {}
    }
    if ($role -notin '1', '2', '3') { throw 'Выберите 1, 2 или 3.' }

    $target = Join-Path $env:LOCALAPPDATA 'AirPrintBridge'
    New-Item -ItemType Directory -Path $target -Force | Out-Null
    $installLock = [IO.File]::Open((Join-Path $target 'update.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
    $exe = Join-Path $target 'AirPrintBridge.exe'
    $client = Join-Path $target 'AirPrintClient.exe'
    $hostWanted = $role -in '2', '3'
    $clientWanted = $role -in '1', '3'
    $hasHost = $hostWanted -or (Test-Path -LiteralPath $exe)
    $hasClient = $clientWanted -or (Test-Path -LiteralPath $client)
    if (Get-Process -Name AirPrintBridge,AirPrintClient -ErrorAction SilentlyContinue) {
        throw 'Закройте окно клиента и выберите «Выход» в трее хоста перед установкой.'
    }
    $versionPath = Join-Path $target 'VERSION'
    $packageVersion = (Get-Content -LiteralPath (Join-Path $PSScriptRoot 'VERSION') -Raw).Trim()
    if (Test-Path -LiteralPath $versionPath) {
        $currentVersion = (Get-Content -LiteralPath $versionPath -Raw).Trim()
        if ([version]$currentVersion -gt [version]$packageVersion) {
            throw 'На ПК уже установлена более новая версия.'
        }
    }

    $shell = New-Object -ComObject WScript.Shell
    if ($hasHost) {
        $renderer = Join-Path $target 'SumatraPDF.exe'
        $temp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
        $archive = Join-Path $temp 'SumatraPDF.zip'
        $rendererHash = '719f689b34f47be8ca105ce8484948474dafde0e106bab599e4a89326070c3d0'
        New-Item -ItemType Directory -Path $temp, $target -Force | Out-Null
        try {
            if (!(Test-Path -LiteralPath $renderer) -or
                (Get-FileHash -LiteralPath $renderer -Algorithm SHA256).Hash -ne $rendererHash) {
                Write-Host 'Downloading the portable PDF print engine from SumatraPDF...'
                [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
                Invoke-WebRequest -UseBasicParsing -TimeoutSec 90 -Uri 'https://www.sumatrapdfreader.org/dl/rel/3.6.1/SumatraPDF-3.6.1-64.zip' -OutFile $archive
                if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne
                    '98b33a518d42986856d225064b0cd2d3643ecf78cbf84ab873d26cc51877a544') {
                    throw 'The SumatraPDF download failed its SHA-256 check.'
                }
                Expand-Archive -LiteralPath $archive -DestinationPath $temp
                Copy-Item -LiteralPath (Join-Path $temp 'SumatraPDF-3.6.1-64.exe') -Destination $renderer -Force
            }
            Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'AirPrintBridge.exe') -Destination $exe -Force
        } finally {
            Remove-Item -LiteralPath $temp -Recurse -Force
        }

        if ($hostWanted) {
            $quotedExe = "'" + $exe.Replace("'", "''") + "'"
            $firewall = @"
`$ErrorActionPreference = 'Stop'
try {
    `$rules = @(
        @{Name='AirPrintBridge-IPP'; Protocol='TCP'; LocalPort=8631},
        @{Name='AirPrintBridge-mDNS'; Protocol='UDP'; LocalPort=5353}
    )
    foreach (`$rule in `$rules) {
        `$existing = Get-NetFirewallRule -Name `$rule.Name -ErrorAction SilentlyContinue
        if (`$existing) {
            `$existing | Remove-NetFirewallRule
        }
        New-NetFirewallRule @rule -DisplayName `$rule.Name -Program $quotedExe -Direction Inbound -Action Allow -Profile Private -RemoteAddress LocalSubnet | Out-Null
    }
    exit 0
} catch {
    Write-Error `$_
    exit 1
}
"@
            $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($firewall))
            Write-Host 'Windows will ask permission to allow AirPrint on private local networks.'
            $admin = Start-Process -FilePath 'powershell.exe' -ArgumentList @('-NoProfile','-WindowStyle','Hidden','-EncodedCommand',$encoded) -Verb RunAs -Wait -PassThru
            if ($admin.ExitCode -ne 0) {
                throw 'Windows Firewall rules could not be installed.'
            }
        }
        $shortcut = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'AirPrint Bridge.lnk'))
        $shortcut.TargetPath = $exe
        $shortcut.WorkingDirectory = $target
        $shortcut.Save()
    }

    if ($hasClient) {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'AirPrintClient.exe') -Destination $client -Force
        $shortcut = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'AirPrint Client.lnk'))
        $shortcut.TargetPath = $client
        $shortcut.WorkingDirectory = $target
        $shortcut.Save()
        $desktop = [Environment]::GetFolderPath('DesktopDirectory')
        if ($desktop) {
            $shortcut = $shell.CreateShortcut((Join-Path $desktop 'AirPrint Client.lnk'))
            $shortcut.TargetPath = $client
            $shortcut.WorkingDirectory = $target
            $shortcut.Save()
        }
        foreach ($extension in 'pdf','png','jpg','jpeg','doc','docx','odt','rtf','xls','xlsx','ods','csv','ppt','pptx','odp','txt') {
            $verb = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey("Software\Classes\SystemFileAssociations\.$extension\shell\AirPrintBridge")
            try {
                $verb.SetValue('', 'Печать на принтере AirPrint')
                $verb.SetValue('Icon', ('"' + $client + '",0'))
                $verb.SetValue('MultiSelectModel', 'Single')
                $command = $verb.CreateSubKey('command')
                try { $command.SetValue('', ('"' + $client + '" "%1"')) } finally { $command.Dispose() }
            } finally { $verb.Dispose() }
        }
    }

    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'Update.ps1') -Destination $target -Force
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'VERSION') -Destination $target -Force
    try {
        $user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
        $taskArguments = '-NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "' + (Join-Path $target 'Update.ps1') + '"'
        $action = New-ScheduledTaskAction -Execute (Join-Path $PSHOME 'powershell.exe') -Argument $taskArguments
        $logon = New-ScheduledTaskTrigger -AtLogOn -User $user
        $principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
        $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit (New-TimeSpan -Minutes 10)
        Register-ScheduledTask -TaskName 'AirPrint Bridge Update' -Action $action -Trigger $logon -Principal $principal -Settings $settings -Force | Out-Null
    } catch {
        Write-Warning ('Автообновление не настроено: ' + $_.Exception.Message)
        if ($graphical) { Write-Output 'AIRPRINT_UPDATE_TASK_UNAVAILABLE' }
        Write-Host 'Обновление можно установить вручную из ZIP нового релиза.'
        if (!$graphical) { [void](Read-Host 'Нажмите Enter для продолжения') }
    }

    if (!$graphical -and $hostWanted) { Start-Process -FilePath $exe -WorkingDirectory $target }
    if (!$graphical -and $clientWanted) { Start-Process -FilePath $client -WorkingDirectory $target }
} catch {
    Write-Host $_.Exception.Message -ForegroundColor Red
    exit 1
} finally {
    if ($installLock) { $installLock.Dispose() }
}
