---
title: "Download LeapMux"
description: "Download LeapMux Desktop for macOS, Windows, or Linux, or install the leapmux binary with Homebrew, the install script, an archive, or Docker."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
---

## Install from an archive

Each release publishes one archive of the `leapmux` binary for each platform on [GitHub Releases](https://github.com/leapmux/leapmux/releases).

{{< tabs >}}
{{< tab name="macOS and Linux" selected=true >}}
Extract the archive for your platform, and start solo mode:

```sh
tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
cd leapmux_<version>_<os>_<arch>
./leapmux up
```

The archive holds `leapmux` and its short name `lmx`. Open `http://127.0.0.1:4327` in your browser, and run `./leapmux down` to stop.
{{< /tab >}}
{{< tab name="Windows" >}}
Extract the archive, and enter the folder of the version:

```powershell
Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
cd .\leapmux\leapmux_<version>_windows_amd64
.\leapmux.exe up
```

Open `http://127.0.0.1:4327` in your browser, and run `.\leapmux.exe down` to stop.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
Download an archive of a release with the GitHub CLI (`gh`). While LeapMux is in pre-release, pass a tag from `gh release list --repo leapmux/leapmux` before `--pattern`:

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

Replace `linux_amd64.tar.gz` with `darwin_arm64.tar.gz`, `linux_arm64.tar.gz`, or `windows_amd64.zip` for your platform.
{{< /tab >}}
{{< /tabs >}}

## Docker

Run one container that holds the whole application, with persistent storage:

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-config:/home/leapmux/.config/leapmux \
  -v leapmux-data:/home/leapmux/.local/share/leapmux \
  -v leapmux-state:/home/leapmux/.local/state/leapmux \
  -e LEAPMUX_MODE=dev \
  ghcr.io/leapmux/leapmux:latest
```

Use `LEAPMUX_MODE=dev` here. The `dev` mode listens on `:4327` inside the container, so `-p 127.0.0.1:4327:4327` reaches it from your host. The `solo` mode listens on `127.0.0.1:4327` inside the container only.

See [Installation](/docs/getting-started/installation/) and the [Production Deployment Checklist](/docs/admin/production-checklist/) for TLS behind a reverse proxy and for a deployment with several users.

## Next steps

- [Quick Start](/docs/getting-started/quick-start/) — start two coding agents in parallel git worktrees in under five minutes.
- [Concepts & Topologies](/docs/getting-started/concepts/) — choose between one machine and a deployment with remote machines.
- [Supported Agents](/docs/reference/supported-agents/) — check each of the {{< agent-provider-count >}} coding agents and its tested features.
