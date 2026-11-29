$ErrorActionPreference = 'Stop'

try {
    if (-not [Environment]::Is64BitOperatingSystem) {
        throw 'This package requires 64-bit Windows.'
    }
    if (Get-Process -Name AirPrintBridge -ErrorAction SilentlyContinue) {
        throw 'Exit AirPrint Bridge from the tray before reinstalling.'
    }

    $target = Join-Path $env:LOCALAPPDATA 'AirPrintBridge'
    $exe = Join-Path $target 'AirPrintBridge.exe'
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
            Invoke-WebRequest -UseBasicParsing -Uri 'https://www.sumatrapdfreader.org/dl/rel/3.6.1/SumatraPDF-3.6.1-64.zip' -OutFile $archive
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
    $admin = Start-Process -FilePath 'powershell.exe' -ArgumentList @('-NoProfile','-EncodedCommand',$encoded) -Verb RunAs -Wait -PassThru
    if ($admin.ExitCode -ne 0) {
        throw 'Windows Firewall rules could not be installed.'
    }

    $shell = New-Object -ComObject WScript.Shell
    $shortcut = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'AirPrint Bridge.lnk'))
    $shortcut.TargetPath = $exe
    $shortcut.WorkingDirectory = $target
    $shortcut.Save()
    Start-Process -FilePath $exe -WorkingDirectory $target
} catch {
    Write-Host $_.Exception.Message -ForegroundColor Red
    exit 1
}
