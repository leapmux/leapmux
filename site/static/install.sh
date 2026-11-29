#!/bin/sh
# Installs the leapmux binary on macOS or Linux.
#
#   curl -fsSL https://leapmux.dev/install.sh | sh
#
# The script reads the release index of the site, downloads the archive for
# this machine, verifies its SHA-256 checksum, and installs `leapmux` and its
# short name `lmx`. It needs no root access.
#
# Environment variables:
#   LEAPMUX_CHANNEL        "stable" or "prerelease". Default: the stable
#                          release when one exists, and else the newest
#                          pre-release.
#   LEAPMUX_INSTALL_DIR    Where to install. Default: $HOME/.local/bin
#   LEAPMUX_RELEASES_URL   Where the release index lives.
#                          Default: https://leapmux.dev/releases
#
# The release index is one text file for each channel, <channel>.txt. A line
# that starts with "#" is a comment. Every other line describes one file:
#
#   <role> <sha256> <size in bytes> <url>
#
# scripts/site-install-script.test.mjs runs this script against a local server.

set -eu

# Everything runs inside main, and the last line of the file calls it. A
# download that stops in the middle therefore runs nothing: without the last
# line the shell only defines functions.

say() {
  printf '%s\n' "$*"
}

fail() {
  printf 'install.sh: %s\n' "$*" >&2
  exit 1
}

have() {
  command -v "$1" >/dev/null 2>&1
}

# Print the role of the archive for this machine, as scripts/release-assets.mjs
# spells it.
detect_role() {
  os=$(uname -s)
  arch=$(uname -m)
  case "$arch" in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) fail "LeapMux has no build for the processor type \"$arch\". See https://leapmux.dev/download/" ;;
  esac
  case "$os" in
    Darwin)
      [ "$arch" = arm64 ] || fail "LeapMux for macOS needs a Mac with Apple Silicon. See https://leapmux.dev/download/"
      say "cli-macos-arm64-tar"
      ;;
    Linux) say "cli-linux-$arch-tar" ;;
    *) fail "This script installs LeapMux on macOS and Linux only. For \"$os\", see https://leapmux.dev/download/" ;;
  esac
}

# fetch <url> <file>: download a URL to a file. Fail on an HTTP error.
fetch() {
  if have curl; then
    curl -fsSL --retry 3 -o "$2" "$1"
  elif have wget; then
    wget -q -O "$2" "$1"
  else
    fail "Install curl or wget first. This script needs one of them to download LeapMux."
  fi
}

# sha256_of <file>: print the SHA-256 checksum of a file in lowercase hex.
sha256_of() {
  if have sha256sum; then
    sha256sum "$1" | cut -d ' ' -f 1
  elif have shasum; then
    shasum -a 256 "$1" | cut -d ' ' -f 1
  else
    fail "Install sha256sum or shasum first. This script needs one of them to verify the download."
  fi
}

# index_line <index file> <role>: print the line of a role, or nothing.
index_line() {
  grep -v '^#' "$1" | grep "^$2 " | head -n 1 || true
}

main() {
  releases_url=${LEAPMUX_RELEASES_URL:-https://leapmux.dev/releases}
  install_dir=${LEAPMUX_INSTALL_DIR:-$HOME/.local/bin}
  channel=${LEAPMUX_CHANNEL:-}
  case "$channel" in
    "" | stable | prerelease) ;;
    *) fail "LEAPMUX_CHANNEL must be \"stable\" or \"prerelease\", not \"$channel\"." ;;
  esac

  have tar || fail "Install tar first. This script needs it to extract LeapMux."
  role=$(detect_role)

  work=$(mktemp -d "${TMPDIR:-/tmp}/leapmux-install.XXXXXX")
  # shellcheck disable=SC2064 # Expand $work now: the trap must remove this directory.
  trap "rm -rf \"$work\"" EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  # With no channel chosen, take the stable release, and else the pre-release.
  line=
  for candidate in ${channel:-stable prerelease}; do
    fetch "$releases_url/$candidate.txt" "$work/index.txt" \
      || fail "Cannot read the release index at $releases_url/$candidate.txt"
    line=$(index_line "$work/index.txt" "$role")
    if [ -n "$line" ]; then
      channel=$candidate
      break
    fi
  done
  if [ -z "$line" ]; then
    # $channel is still the choice of the user here, or empty without one.
    if [ -n "$channel" ]; then
      fail "The channel \"$channel\" holds no LeapMux build for this machine ($role). See https://leapmux.dev/download/"
    fi
    fail "The release index holds no LeapMux build for this machine ($role). See https://leapmux.dev/download/"
  fi

  # shellcheck disable=SC2086 # Split the line into its four fields.
  set -- $line
  [ "$#" -eq 4 ] || fail "The release index has a malformed line for $role."
  expected=$2
  url=$4
  # An index that came over HTTPS must not send the download over plain HTTP.
  case "$releases_url" in
    https://*)
      case "$url" in
        https://*) ;;
        *) fail "The release index points at a download that does not use HTTPS: $url" ;;
      esac
      ;;
  esac

  say "Downloading LeapMux ($channel) from $url"
  fetch "$url" "$work/leapmux.tar.gz" || fail "Cannot download $url"
  actual=$(sha256_of "$work/leapmux.tar.gz")
  [ "$actual" = "$expected" ] || fail "The checksum of the download is wrong. Expected $expected, got $actual. Nothing was installed."

  mkdir "$work/extract"
  tar -xzf "$work/leapmux.tar.gz" -C "$work/extract" || fail "Cannot extract the download."
  binary=$(find "$work/extract" -type f -name leapmux | head -n 1)
  [ -n "$binary" ] || fail "The download holds no leapmux binary."

  mkdir -p "$install_dir" || fail "Cannot create $install_dir"
  # Write beside the target and rename, so that a running leapmux keeps its
  # old file and no reader ever sees a half-written binary.
  cp "$binary" "$install_dir/.leapmux.new" || fail "Cannot write to $install_dir"
  chmod 755 "$install_dir/.leapmux.new"
  mv -f "$install_dir/.leapmux.new" "$install_dir/leapmux"
  ln -sf leapmux "$install_dir/lmx"

  say "Installed $install_dir/leapmux and $install_dir/lmx"
  case ":$PATH:" in
    *":$install_dir:"*) ;;
    *)
      say ""
      say "$install_dir is not on your PATH. Add this line to the startup file of your shell:"
      say "  export PATH=\"$install_dir:\$PATH\""
      ;;
  esac
  say ""
  say "Start LeapMux with:  leapmux up"
  say "Then open http://127.0.0.1:4327 in your browser."
  say "Quick start: https://leapmux.dev/docs/getting-started/quick-start/"
}

main "$@"
