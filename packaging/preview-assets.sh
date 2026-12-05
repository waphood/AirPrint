#!/bin/sh
set -eu

scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
destination=cmd/airprint-client/ui/vendor
mkdir -p "$destination" "$scratch/js" "$scratch/lib"

download() {
  curl -fsSL --retry 3 --max-time 120 "$1" -o "$scratch/package.tgz"
  printf '%s  %s\n' "$2" "$scratch/package.tgz" | shasum -a 256 -c -
  shift 2
  tar -xzf "$scratch/package.tgz" "$@"
}

download https://registry.npmjs.org/pdfjs-dist/-/pdfjs-dist-4.10.38.tgz \
  1011b38553532d7078c59f26b15a471f8dae00f101b60e2add9b8511737a1ce0 \
  -C "$scratch/js" package/legacy/build/pdf.min.mjs package/legacy/build/pdf.worker.min.mjs \
  package/cmaps package/standard_fonts package/LICENSE
download https://registry.npmjs.org/pdf-lib/-/pdf-lib-1.17.1.tgz \
  a7cc1eaf12e41e612a7be581162a63b18118aefc01e90f6a1f35347b1f324a1c \
  -C "$scratch/lib" package/dist/pdf-lib.min.js package/LICENSE.md

cp "$scratch/js/package/legacy/build/"*.mjs "$destination/"
cp -R "$scratch/js/package/cmaps" "$scratch/js/package/standard_fonts" "$destination/"
cp "$scratch/js/package/LICENSE" "$destination/PDF.js-LICENSE"
cp "$scratch/lib/package/dist/pdf-lib.min.js" "$destination/"
cp "$scratch/lib/package/LICENSE.md" "$destination/pdf-lib-LICENSE"
