#!/bin/sh
# Linux display probe (plan Item 3): builds one image per display server and
# runs linux-window.mjs in each. Usage: sh run-all.sh   (needs Docker; arm64
# stands for amd64). Reports go to ./out/*.log; summarize them with
#   python3 summarize.py out/*.log
set -u
D=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$D/out"
for n in base mutter kwin sway; do
  docker build -q --platform linux/arm64 -t "leapmux-probe-display-$n" "$D/$n" > /dev/null || { echo "build failed: $n"; exit 1; }
done
docker run --rm --platform linux/arm64 -v "$D:/probe:ro" -v "$D/out:/work" leapmux-probe-display-base sh /probe/run-x11.sh > "$D/out/x11.log" 2>&1
for c in mutter kwin sway; do
  # kwin_wayland carries the cap_sys_nice file capability; Docker refuses to
  # start it unless the container has that capability.
  docker run --rm --platform linux/arm64 --cap-add SYS_NICE -v "$D:/probe:ro" -v "$D/out:/work" \
    "leapmux-probe-display-$c" dbus-run-session -- sh /probe/run-wayland.sh "$c" > "$D/out/$c.log" 2>&1
done
python3 "$D/summarize.py" "$D"/out/x11.log "$D"/out/mutter.log "$D"/out/kwin.log "$D"/out/sway.log
