#!/bin/sh
set -eu
sh packaging/preview-assets.sh
output=$1
mkdir -p "$output"
output=$(cd "$output" && pwd)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir -p "$scratch/Program"

(
  cd cmd/airprint-client
  go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest client.manifest -ico ../../tray.ico -o client_windows_amd64.syso
)
(
  cd cmd/airprint-setup
  go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest ../airprint-client/client.manifest -ico ../../tray.ico -o setup_windows_amd64.syso
)
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
go build -trimpath -ldflags="-s -w -H=windowsgui" -o "$scratch/Program/AirPrintBridge.exe" .
go build -trimpath -ldflags="-s -w -H=windowsgui" -o "$scratch/Program/AirPrintClient.exe" ./cmd/airprint-client
go build -trimpath -ldflags="-s -w -H=windowsgui" -o "$scratch/Install.exe" ./cmd/airprint-setup
cp "$scratch/Install.exe" "$scratch/Uninstall.exe"
cp Install.ps1 Uninstall.ps1 Update.ps1 VERSION LICENSE "$scratch/Program/"
packaging/licenses.sh "$scratch/Program/THIRD-PARTY-LICENSES.txt" . ./cmd/airprint-client ./cmd/airprint-setup
(
  cd "$scratch/Program"
  zip -q "$output/AirPrintBridge-Host-Client-Windows-x64.zip" ./*
)
(
  cd "$scratch"
  zip -qr "$output/AirPrintBridge-Setup-Windows-x64.zip" Install.exe Uninstall.exe Program
)
