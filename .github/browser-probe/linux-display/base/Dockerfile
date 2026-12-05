FROM debian:trixie
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends \
      chromium nodejs xvfb openbox xdotool x11-utils x11-xserver-utils xwayland dbus dbus-x11 \
      fonts-dejavu-core ca-certificates procps && rm -rf /var/lib/apt/lists/*
ENV XDG_RUNTIME_DIR=/run/xdg
RUN mkdir -p /run/xdg && chmod 0700 /run/xdg
