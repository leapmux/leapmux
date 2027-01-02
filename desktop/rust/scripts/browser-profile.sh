#!/bin/sh
# dpkg runs this as postinst (configure) and prerm (remove). An upgrade
# replaces the profile in place. It must never prevent a package operation.
set -eu
source=/usr/share/leapmux/leapmux-browser.apparmor
target=/etc/apparmor.d/leapmux-browser
case "${1:-}" in
  configure|remove) ;;
  *) exit 0 ;;
esac
[ -f "$source" ] && [ -d /etc/apparmor.d ] || exit 0
[ ! -e /.dockerenv ] && [ ! -e /run/.containerenv ] || exit 0
if systemd-detect-virt --container --quiet 2>/dev/null; then exit 0; fi
[ -f /sys/module/apparmor/parameters/enabled ] && grep -q '^Y' /sys/module/apparmor/parameters/enabled || exit 0
command -v apparmor_parser >/dev/null 2>&1 || exit 0
apparmor_parser -Q -K "$source" >/dev/null 2>&1 || exit 0
# Only the first line identifies a LeapMux profile across versions. Leave
# local overrides and profiles without that line to the administrator.
if [ -e "$target" ] || [ -L "$target" ]; then
  marker=$(head -n 1 "$source") || exit 0
  if [ -L "$target" ] || [ ! -f "$target" ] || [ -z "$marker" ] || [ "$(head -n 1 "$target")" != "$marker" ]; then
    echo "LeapMux kept the existing AppArmor profile in $target." >&2
    exit 0
  fi
  if [ "$1" = remove ]; then
    apparmor_parser -R "$target" || :
    rm -f "$target" || :
  fi
fi
[ "$1" = configure ] || exit 0
if ! install -C -m 0644 "$source" "$target" || ! apparmor_parser -r -K "$target"; then
  echo "Could not load the LeapMux browser profile. Run leapmux daemon worker browser setup." >&2
fi
exit 0
