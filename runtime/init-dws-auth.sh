#!/bin/sh
set -eu

mkdir -p /workspace/projects/.tugantry-browser /workspace/.tugantry/filebrowser

source_file=/var/run/secrets/tugantry/dws/auth-bundle
target=/tmp/dws-auth.b64
marker=/home/tugantry/.tugantry-dws-restored
if [ ! -s "$source_file" ]; then exit 0; fi
umask 077
cp "$source_file" "$target"
trap 'rm -f "$target"' EXIT
HOME=/home/tugantry dws auth import --input "$target" --base64 --force >/dev/null
: > "$marker"
