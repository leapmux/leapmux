#!/bin/sh
# $1 = mutter | kwin | sway. Starts the compositor headless, then runs the probe
# natively on Wayland and under its XWayland.
cd /work
export XDG_RUNTIME_DIR=/run/xdg
mkdir -p /tmp/.X11-unix && chmod 1777 /tmp/.X11-unix
comp=$1
case $comp in
  mutter) mutter --headless --wayland --virtual-monitor 1600x1000 --wayland-display wayland-9 > /work/$comp-compositor.log 2>&1 & ;;
  kwin) kwin_wayland --virtual --width 1600 --height 1000 --xwayland --socket wayland-9 --no-lockscreen --no-global-shortcuts > /work/$comp-compositor.log 2>&1 & ;;
  sway)
    printf 'xwayland enable\noutput HEADLESS-1 resolution 1600x1000\n' > /work/sway.config
    WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 WLR_RENDERER=pixman sway -c /work/sway.config > /work/$comp-compositor.log 2>&1 & ;;
esac
for i in $(seq 1 100); do ls "$XDG_RUNTIME_DIR" | grep -q '^wayland-[0-9]*$' && break; sleep 0.1; done
sleep 2
export WAYLAND_DISPLAY=$(ls "$XDG_RUNTIME_DIR" | grep '^wayland-[0-9]*$' | head -1)
echo "WAYLAND_DISPLAY=$WAYLAND_DISPLAY X sockets: $(ls /tmp/.X11-unix 2>/dev/null | tr '\n' ' ')"
CHROME=/usr/bin/chromium OZONE=wayland LABEL="$comp, native Wayland" node --experimental-websocket /probe/linux-window.mjs
# The compositor may open more than one X socket; use the first one that answers.
x=''
for s in $(ls /tmp/.X11-unix 2>/dev/null); do d=$(echo "$s" | sed 's/^X/:/'); DISPLAY=$d xdpyinfo > /dev/null 2>&1 && { x=$d; break; }; done
if [ -n "$x" ]; then
  DISPLAY=$x CHROME=/usr/bin/chromium OZONE=x11 LABEL="$comp, XWayland ($x)" node --experimental-websocket /probe/linux-window.mjs
else
  echo '{"label":"'$comp', XWayland","error":"no X socket"}'
fi
echo "--- compositor log tail"; tail -5 /work/$comp-compositor.log
