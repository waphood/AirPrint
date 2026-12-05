#!/bin/sh
set -eu
target=$1
shift
modules=$(mktemp)
trap 'rm -f "$modules"' EXIT
go list -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}}|{{.Module.Dir}}{{end}}' "$@" | sort -u > "$modules"
{
  printf 'Go standard library\n'
  cat "$(go env GOROOT)/LICENSE"
  while IFS='|' read -r name dir; do
    [ -n "$name" ] || continue
    for notice in "$dir"/LICENSE* "$dir"/COPYING* "$dir"/NOTICE*; do
      [ -f "$notice" ] || continue
      printf '\n\n%s (%s)\n' "$name" "$(basename "$notice")"
      cat "$notice"
    done
  done < "$modules"
  for notice in cmd/airprint-client/ui/vendor/*-LICENSE cmd/airprint-client/ui/vendor/*/LICENSE*; do
    [ -f "$notice" ] || continue
    printf '\n\n%s\n' "$notice"
    cat "$notice"
  done
} > "$target"
