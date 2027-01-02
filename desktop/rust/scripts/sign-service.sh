#!/bin/bash
# Both packages use this service. Its helper must retain a valid ticket when
# the Worker publishes the helper outside the signed outer app.
set -euo pipefail
if [[ $# -ne 1 && ( $# -ne 2 || "$2" != --notarize ) ]]; then
  echo "usage: $0 <service-app> [--notarize]" >&2
  exit 2
fi
service=$1
for app in "$service/Contents/Helpers/LeapMux Computer Use.app" "$service"; do
  codesign --force --options runtime --timestamp --sign "${MACOS_CODESIGN_IDENTITY:?}" "$app"
  codesign --verify --deep --strict --verbose=2 "$app"
  [[ ${2:-} == --notarize ]] || continue
  archive=$(mktemp -d)
  trap 'rm -rf "$archive"' EXIT
  ditto -c -k --keepParent "$app" "$archive/bundle.zip"
  "$(dirname "$0")/notarize-macos.sh" --no-staple "$archive/bundle.zip"
  xcrun stapler staple "$app"
  xcrun stapler validate "$app"
  spctl --assess --verbose --type exec "$app"
  rm -rf "$archive"
done
