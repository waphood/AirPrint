#!/bin/sh
set -eu

source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
data_dir=${XDG_DATA_HOME:-"$HOME/.local/share"}
app_dir="$data_dir/airprint-client"
applications="$data_dir/applications"

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) printf '%s\n' 'Эта архитектура Linux не поддерживается.' >&2; exit 1 ;;
esac
if [ ! -f "$source_dir/Program/airprint-client-$arch" ]; then
  printf '%s\n' 'Распакуйте архив целиком.' >&2
  exit 1
fi

install -d "$app_dir" "$applications"
install -m 755 "$source_dir/Program/airprint-client-$arch" "$app_dir/airprint-client"
# The desktop-entry parser expands % field codes and processes quoted escapes.
escaped=$(printf '%s' "$app_dir/airprint-client" | sed 's/\\/\\\\\\\\/g; s/["`$]/\\\\&/g; s/%/%%/g')
desktop="$applications/airprint-client.desktop"
cat > "$desktop" <<ENTRY
[Desktop Entry]
Type=Application
Name=AirPrint Client
Comment=Отправка файлов на хост AirPrint Bridge
Exec="$escaped" %F
Icon=printer
Terminal=false
Categories=Utility;
MimeType=application/pdf;image/png;image/jpeg;application/msword;application/vnd.openxmlformats-officedocument.wordprocessingml.document;application/vnd.ms-excel;application/vnd.openxmlformats-officedocument.spreadsheetml.sheet;application/vnd.ms-powerpoint;application/vnd.openxmlformats-officedocument.presentationml.presentation;application/vnd.oasis.opendocument.text;application/vnd.oasis.opendocument.spreadsheet;application/vnd.oasis.opendocument.presentation;text/plain;text/csv;application/rtf;
ENTRY
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$applications"
fi
printf '%s\n' 'AirPrint Client добавлен в меню приложений и в «Открыть с помощью».'
