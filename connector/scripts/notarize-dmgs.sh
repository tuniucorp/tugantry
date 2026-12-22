#!/usr/bin/env bash
set -euo pipefail

profile="${TUGANTRY_NOTARY_PROFILE:-tugantry-connector}"
version="$(node -p "require('./package.json').version")"

shopt -s nullglob
dmgs=(
  "src-tauri/target/aarch64-apple-darwin/release/bundle/dmg/TuGantry Connector_${version}_aarch64.dmg"
  "src-tauri/target/x86_64-apple-darwin/release/bundle/dmg/TuGantry Connector_${version}_x64.dmg"
)
shopt -u nullglob

if [[ "${#dmgs[@]}" -eq 0 ]]; then
  echo "missing Connector DMG for version ${version} under src-tauri/target/*/release/bundle/dmg/" >&2
  exit 1
fi

for dmg in "${dmgs[@]}"; do
  if [[ ! -f "$dmg" ]]; then
    echo "missing Connector DMG: $dmg" >&2
    exit 1
  fi

  xcrun notarytool submit "$dmg" \
    --keychain-profile "$profile" \
    --wait
  xcrun stapler staple "$dmg"
  xcrun stapler validate "$dmg"
  spctl -a -t open --context context:primary-signature -vv "$dmg"
done
