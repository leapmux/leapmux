#!/bin/sh
cd /work
Xvfb :99 -screen 0 1600x1000x24 -nolisten tcp > /work/xvfb.log 2>&1 &
export DISPLAY=:99
for i in $(seq 1 50); do xdpyinfo > /dev/null 2>&1 && break; sleep 0.1; done
openbox > /work/openbox.log 2>&1 &
sleep 1
node --version
CHROME=/usr/bin/chromium OZONE=x11 INJECT=xdotool LABEL="X11 (Xvfb + Openbox)" node --experimental-websocket /probe/linux-window.mjs
