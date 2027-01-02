#!/bin/bash
# Compare the leaf certificate and the designated requirement that macOS checks
# across updates. The executable hash differs between builds.
set -euo pipefail
app=$1
test "$#" -eq 1
test "$(plutil -extract CFBundleIdentifier raw -- "$app/Contents/Info.plist")" = dev.leapmux.computer
codesign --verify --strict -R 'identifier "dev.leapmux.computer" and anchor apple generic' "$app"
prefix="$RUNNER_TEMP/helper-cert"
codesign -d --extract-certificates="$prefix" "$app"
requirement=$(codesign -d -r- "$app")
test -n "$requirement"
digest=$({ cat "${prefix}0"; printf '%s' "$requirement"; } | shasum -a 256)
printf 'helper=%s\n' "${digest%% *}" >> "$GITHUB_OUTPUT"
