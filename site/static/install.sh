#!/bin/sh
# Installs the leapmux binary on macOS or Linux.
#
#   curl -fsSL https://leapmux.dev/install.sh | sh
#
# The script reads the release index of the site, downloads the archive for
# this machine, verifies its SHA-256 checksum, and installs `leapmux` and its
# short name `lmx`. The archive includes LeapMux Computer Use for Computer tabs.
# The installer keeps the macOS app intact. It needs no root access.
#
# Environment variables:
#   LEAPMUX_CHANNEL        Install the newest release of a channel, "stable" or
#                          "prerelease". Default: the stable release when one
#                          exists, and else the newest pre-release.
#   LEAPMUX_VERSION        Install this release: a version, such as "1.2.3",
#                          or the tag of a pre-release, such as
#                          "prerelease-20261222-083440".
#                          https://github.com/leapmux/leapmux/releases lists
#                          them. Only the three newest pre-releases exist.
#   LEAPMUX_INSTALL_DIR    Where to install. Default: $HOME/.local/bin
#   LEAPMUX_RELEASES_URL   Where the release index lives.
#                          Default: https://leapmux.dev/releases
#
# The release index is one text file for each channel, <channel>.txt, one for
# each release, <tag>.txt, and default.txt, the index of the channel that the
# site offers by default. A line
# that starts with "#" is a comment, and "# channel: <channel>" states the
# channel of the file. Every other line describes one file:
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
    *) fail "LeapMux has no build for the processor type \"$arch\". See $download_page" ;;
  esac
  case "$os" in
    Darwin)
      # A shell that Rosetta translates reports x86_64 on Apple Silicon, so
      # ask the hardware. An Intel Mac knows no hw.optional.arm64.
      if [ "$arch" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
        arch=arm64
      fi
      [ "$arch" = arm64 ] || fail "LeapMux for macOS needs a Mac with Apple Silicon. See $download_page"
      say "cli-macos-arm64-tar"
      ;;
    Linux) say "cli-linux-$arch-tar" ;;
    *) fail "This script installs LeapMux on macOS and Linux only. For \"$os\", see $download_page" ;;
  esac
}

# fetch <url> <file>: download a URL to a file. Fail on an HTTP error.
#
# curl keeps an HTTPS URL on HTTPS through every redirect. GNU and BusyBox
# wget have no such option for one download, so with wget only the checksum in
# the index guards the archive.
fetch() {
  if have curl; then
    # curl 8.14.1, which macOS 27.3 includes, exits with 0 after a failed
    # request when --retry is set. Such a request writes no file, so check the
    # file too.
    case "$1" in
      https://*) curl -fsSL --retry 3 --proto '=https' --proto-redir '=https' -o "$2" "$1" ;;
      *) curl -fsSL --retry 3 -o "$2" "$1" ;;
    esac && [ -f "$2" ]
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

# index_channel <index file>: print the channel that the index states.
index_channel() {
  sed -n 's/^# channel: //p' "$1" | head -n 1
}

# release_tag <version>: print the tag of the release that LEAPMUX_VERSION
# selects, or nothing when it has no valid form.
release_tag() {
  # sed reads one line at a time, so refuse a value with a line break first.
  case "$1" in
    *[!0-9A-Za-z.-]*) return ;;
  esac
  printf '%s\n' "$1" \
    | sed -n -E 's/^v?([0-9]+\.[0-9]+\.[0-9]+)$/v\1/p; s/^(prerelease-[0-9]{8}-[0-9]{6})$/\1/p'
}

# install_program <file> <name>: put a program into the install directory.
#
# Write beside the target and rename, so that a running program keeps its old
# file and no reader ever sees a half-written binary.
install_program() {
  cp "$1" "$install_dir/.$2.new" || fail "Cannot write to $install_dir"
  chmod 755 "$install_dir/.$2.new"
  mv -f "$install_dir/.$2.new" "$install_dir/$2"
}

# Keep the old app until the replacement is ready. The exit trap also
# handles an interrupt after mv returned but before the next command ran.
cleanup_install() {
  trap '' HUP INT TERM
  rm -rf "$work"
  [ -n "$stage" ] || return 0
  if [ -d "$stage/old" ] && [ ! -e "$install_dir/$app" ]; then
    if ! mv "$stage/old" "$install_dir/$app"; then
      printf 'Restore %s from %s/old\n' "$app" "$stage" >&2
      return 1
    fi
  fi
  rm -rf "$stage"
}

install_service() {
  service="$package/$app"
  [ -f "$service/Contents/Info.plist" ] &&
    [ -x "$service/Contents/MacOS/leapmux" ] &&
    [ -f "$service/$helper/Contents/Info.plist" ] &&
    [ -x "$service/$helper/Contents/MacOS/leapmux-computer-use" ] ||
    fail "The download holds an incomplete $app."
  stage=$(mktemp -d "$install_dir/.leapmux.XXXXXX")
  cp -Rp "$service" "$stage/$app" || fail "Cannot copy $app to $stage"
  codesign --verify --strict "$stage/$app/$helper" || fail "Cannot verify LeapMux Computer Use."
  codesign --verify --deep --strict "$stage/$app" || fail "Cannot verify LeapMux Service."
  ln -s "$app/Contents/MacOS/leapmux" "$stage/leapmux"
  if [ -e "$install_dir/$app" ] || [ -L "$install_dir/$app" ]; then
    mv "$install_dir/$app" "$stage/old" || fail "Cannot replace $install_dir/$app"
  fi
  mv "$stage/$app" "$install_dir/$app" || fail "Cannot install $app"
  mv -f "$stage/leapmux" "$install_dir/leapmux"
}

main() {
  download_page=https://leapmux.dev/download/
  releases_url=${LEAPMUX_RELEASES_URL:-https://leapmux.dev/releases}
  install_dir=${LEAPMUX_INSTALL_DIR:-$HOME/.local/bin}
  channel=${LEAPMUX_CHANNEL:-}
  case "$channel" in
    "" | stable | prerelease) ;;
    *) fail "LEAPMUX_CHANNEL must be \"stable\" or \"prerelease\", not \"$channel\"." ;;
  esac
  version=${LEAPMUX_VERSION:-}
  tag=
  if [ -n "$version" ]; then
    [ -z "$channel" ] || fail "Set LEAPMUX_VERSION or LEAPMUX_CHANNEL, not both."
    tag=$(release_tag "$version")
    [ -n "$tag" ] || fail "LEAPMUX_VERSION must be a version, such as \"1.2.3\", or the tag of a pre-release, such as \"prerelease-20261222-083440\", not \"$version\"."
  fi

  have tar || fail "Install tar first. This script needs it to extract LeapMux."
  role=$(detect_role)

  work=$(mktemp -d "${TMPDIR:-/tmp}/leapmux-install.XXXXXX")
  stage=
  trap cleanup_install EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM

  # With no channel chosen, the site's default index decides: the stable
  # release when one exists, and else the newest pre-release.
  index=${tag:-${channel:-default}}
  if ! fetch "$releases_url/$index.txt" "$work/index.txt"; then
    [ -z "$tag" ] || fail "Cannot read the index of the release \"$tag\" at $releases_url/$index.txt. https://github.com/leapmux/leapmux/releases lists the releases that exist."
    fail "Cannot read the release index at $releases_url/$index.txt"
  fi
  line=$(index_line "$work/index.txt" "$role")
  if [ -z "$line" ]; then
    [ -z "$tag" ] || fail "The release \"$tag\" holds no LeapMux build for this machine ($role)."
    # $channel is still the choice of the user here, or empty without one.
    if [ -n "$channel" ]; then
      fail "The channel \"$channel\" holds no LeapMux build for this machine ($role). See $download_page"
    fi
    fail "The release index holds no LeapMux build for this machine ($role). See $download_page"
  fi
  channel=$(index_channel "$work/index.txt")
  channel=${channel:-$index}

  # Split the line into its four fields. With pathname expansion off, a field
  # such as a URL with "?" stays as it is, whatever the files of the working
  # directory.
  set -f
  # shellcheck disable=SC2086 # Split the line into its four fields.
  set -- $line
  set +f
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

  say "Downloading LeapMux (${tag:-$channel}) from $url"
  fetch "$url" "$work/leapmux.tar.gz" || fail "Cannot download $url"
  actual=$(sha256_of "$work/leapmux.tar.gz")
  [ "$actual" = "$expected" ] || fail "The checksum of the download is wrong. Expected $expected, got $actual. Nothing was installed."

  mkdir "$work/extract"
  tar -xzf "$work/leapmux.tar.gz" -C "$work/extract" || fail "Cannot extract the download."
  binary=$(find "$work/extract" -maxdepth 2 \( -type f -o -type l \) -name leapmux | head -n 1)
  [ -n "$binary" ] || fail "The download holds no leapmux binary."
  package=$(dirname "$binary")
  companion=
  mkdir -p "$install_dir" || fail "Cannot create $install_dir"
  # Install the complete app, including its signature. A recursive search for the
  # executable would take it out of the bundle that owns its permissions.
  app="LeapMux Service.app"
  helper="Contents/Helpers/LeapMux Computer Use.app"
  if [ -d "$package/$app" ] || [ -L "$binary" ]; then
    install_service
    companion=$app/$helper
  else
    if [ -f "$package/leapmux-computer-use" ]; then
      companion=leapmux-computer-use
      install_program "$package/$companion" "$companion"
    fi
    install_program "$binary" leapmux
  fi
  ln -sf leapmux "$install_dir/lmx"

  say "Installed $install_dir/leapmux and $install_dir/lmx"
  [ -z "$companion" ] || say "Installed $install_dir/$companion for Computer tabs"
  # The shell that ran this script finds `leapmux` only when the install
  # directory is on its PATH, so the start command states the path otherwise.
  start=leapmux
  case ":$PATH:" in
    *":$install_dir:"*) ;;
    *)
      start=$install_dir/leapmux
      say ""
      say "$install_dir is not on your PATH. Add this line to the startup file of your shell:"
      say "  export PATH=\"$install_dir:\$PATH\""
      ;;
  esac
  say ""
  say "Start LeapMux with:  $start up"
  say "Then open http://127.0.0.1:4327 in your browser."
  say "Quick start: https://leapmux.dev/docs/getting-started/quick-start/"
}

main "$@"
