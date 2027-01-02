#!/bin/bash
# Stage the icons after Tauri builds Desktop and before signing any bundle.
# Each pair gives the artwork (desktop or computer) and the app that uses it.
# LeapMux Service can use the desktop artwork too.
set -euo pipefail

# Icon Composer requires Xcode 26. The Command Line Tools also install a
# stub called xcodebuild, so finding that executable is insufficient.
version="$(xcodebuild -version 2>/dev/null || :)"
major="$(awk '/^Xcode / { print int($2) }' <<< "$version")"
if [[ ${major:-0} -lt 26 ]] || ! xcrun --find actool >/dev/null 2>&1; then
  version=""
fi
if [[ ${1:-} = --context ]]; then
  echo "${version:-icns}/${LEAPMUX_REQUIRE_MACOS_CATALOG:-false}"
  exit 0
fi
if (( $# == 0 || $# % 2 != 0 )); then
  echo "Usage: $0 <artwork> <app-path> [<artwork> <app-path> ...]" >&2
  exit 2
fi

if [[ -z "$version" ]]; then
  if [[ ${LEAPMUX_REQUIRE_MACOS_CATALOG:-false} = true ]]; then
    echo "Release icons require Xcode 26 or later with actool." >&2
    exit 1
  fi
  echo "Xcode 26 or later with actool is unavailable. Using ICNS icons only." >&2
fi

root="$(cd "$(dirname "$0")/../../.." && pwd)"
work="$(mktemp -d "$root/desktop/rust/icons/catalog.XXXXXXXX")"
trap 'rm -rf "$work"' EXIT
while (( $# )); do
  artwork="$1"
  contents="$2/Contents"
  shift 2
  plist="$contents/Info.plist"
  resources="$contents/Resources"
  icon="$(plutil -extract CFBundleIconFile raw -- "$plist")"
  mkdir -p "$resources"
  # actool emits only a few ICNS sizes. Keep the full set for older Macs.
  iconutil -c icns "$root/desktop/rust/icons/$artwork.iconset" -o "$resources/$icon"
  if [[ -z "$version" ]]; then
    rm -f "$resources/Assets.car"
    if plutil -extract CFBundleIconName raw -- "$plist" >/dev/null 2>&1; then
      plutil -remove CFBundleIconName -- "$plist"
    fi
    continue
  fi

  output="$work/$artwork"
  if [[ ! -d "$output" ]]; then
    mkdir "$output"
    xcrun actool --compile "$output" --platform macosx --target-device mac \
      --minimum-deployment-target 14.0 --app-icon AppIcon \
      --output-partial-info-plist "$output/asset.plist" --warnings --errors \
      "$root/icons/$artwork/AppIcon.icon"
    if [[ ! -s "$output/Assets.car" ]]; then
      echo "actool produced no catalog for $artwork." >&2
      exit 1
    fi
  fi
  cp "$output/Assets.car" "$resources/Assets.car"
  plutil -replace CFBundleIconName -string AppIcon -- "$plist"
done
