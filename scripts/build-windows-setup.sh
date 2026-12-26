#!/usr/bin/env bash
# Makes the Windows setup file from a folder scripts/build-windows.sh built,
# signed first if it is to be:
#
#   SPYTIFY_VERSION=2.0.0 scripts/build-windows-setup.sh dist/spytify-2.0.0-windows-amd64 dist/spytify-2.0.0-windows-setup.exe
#
# It installs ffmpeg and opengl\ only on a computer that has none of its own.
# When the folder has vbcable\ (SPYTIFY_VBCABLE=1), the setup file and its
# uninstaller each have a box for VB-CABLE.
#
# With SPYTIFY_WINDOWS_PFX, scripts/sign-windows.sh signs the uninstaller and
# the setup file. Needs NSIS (Debian: apt install nsis).
set -euo pipefail

usage="usage: build-windows-setup.sh <built folder> <setup.exe>"
app="$(realpath "${1:?$usage}")"
out="$(realpath -m "${2:?$usage}")"
cd "$(dirname "$0")/.."
version="$(scripts/version.sh)"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for f in Spytify.exe spytifyd.exe spytify-cli.exe spytify-tap.exe ffmpeg.exe opengl/opengl32.dll; do
  [ -f "$app/$f" ] || { echo "$app has no $f: run scripts/build-windows.sh first" >&2; exit 1; }
done

# What the uninstaller deletes: each file by name, then the folders left
# empty, the deepest first. $INSTDIR is NSIS's.
# shellcheck disable=SC2016
(
  cd "$app"
  find . -type f | sed 's|^\./||; s|/|\\|g; s|.*|Delete "$INSTDIR\\&"|'
  find . -mindepth 1 -depth -type d | sed 's|^\./||; s|/|\\|g; s|.*|RMDir "$INSTDIR\\&"|'
) > "$tmp/files.nsh"

go run ./internal/tools/genico -o "$tmp/spytify.ico" assets/logo256px.png

defines=("-DVERSION=$version" "-DVERSION4=${version%%[-+]*}.0" "-DOUT=$out" "-DAPP=$app"
  "-DFILES=$tmp/files.nsh" "-DICON=$tmp/spytify.ico")
[ -f "$app/vbcable/VBCABLE_Setup_x64.exe" ] && defines+=("-DVBCABLE")
[ -n "${SPYTIFY_WINDOWS_PFX:-}" ] && defines+=("-DSIGN=$PWD/scripts/sign-windows.sh")

mkdir -p "$(dirname "$out")"
makensis -V2 -WX "${defines[@]}" windows/installer/spytify.nsi
[ -n "${SPYTIFY_WINDOWS_PFX:-}" ] && scripts/sign-windows.sh "$out"
echo "made $out"
