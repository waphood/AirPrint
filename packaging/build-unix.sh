#!/bin/sh
set -eu
sh packaging/preview-assets.sh
output=$1
mkdir -p "$output"
output=$(cd "$output" && pwd)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
version=$(tr -d '\r\n' < VERSION)
export CGO_ENABLED=0

case "$(uname -s)" in
  Linux)
    cp packaging/linux/Install.sh "$scratch/Install.sh"
    mkdir "$scratch/Program"
    cp LICENSE "$scratch/Program/LICENSE"
    GOOS=linux GOARCH=amd64 packaging/licenses.sh "$scratch/Program/THIRD-PARTY-LICENSES.txt" ./cmd/airprint-client
    for arch in amd64 arm64; do
      GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$scratch/Program/airprint-client-$arch" ./cmd/airprint-client
    done
    tar -C "$scratch" -czf "$output/AirPrintClient-Linux.tar.gz" Install.sh Program
    ;;
  Darwin)
    app="$scratch/AirPrint Client.app"
    mkdir -p "$app/Contents/MacOS"
    mkdir "$app/Contents/Resources"
    cp LICENSE "$app/Contents/Resources/LICENSE"
    GOOS=darwin GOARCH=arm64 packaging/licenses.sh "$app/Contents/Resources/THIRD-PARTY-LICENSES.txt" ./cmd/airprint-client
    sed "s/APP_VERSION/$version/g" packaging/macos/Info.plist > "$app/Contents/Info.plist"
    for arch in amd64 arm64; do
      GOOS=darwin GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$scratch/client-$arch" ./cmd/airprint-client
      case "$arch" in amd64) swift_arch=x86_64 ;; *) swift_arch=arm64 ;; esac
      xcrun swiftc -O -target "$swift_arch-apple-macos12.0" packaging/macos/Launcher.swift -o "$scratch/launcher-$arch"
    done
    lipo -create "$scratch/client-amd64" "$scratch/client-arm64" -output "$app/Contents/MacOS/airprint-client"
    lipo -create "$scratch/launcher-amd64" "$scratch/launcher-arm64" -output "$app/Contents/MacOS/Launcher"
    codesign --force --deep --sign - "$app"
    codesign --verify --deep --strict "$app"
    ditto -c -k --keepParent "$app" "$output/AirPrintClient-macOS.zip"
    ;;
  *) exit 1 ;;
esac
