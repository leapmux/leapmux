---
title: "Download LeapMux"
description: "Download LeapMux Desktop for macOS, Windows, or Linux, or install the leapmux command with the install script, Homebrew, an archive, or a container."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
---

## Install from an archive

An archive holds the `leapmux` command for one system. The archives for Linux and Windows also hold `leapmux-computer-use`, which Computer tabs need. Keep both programs in one folder. Use an archive on Windows, or when you cannot use the install script. Download the file for your system from the list above. In the commands below, replace `<version>`, `<os>`, and `<arch>` with the parts of the file name.

{{< tabs >}}
{{< tab name="macOS and Linux" selected=true >}}
1. In the folder of the download, extract the archive, and go to its folder:

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. Start LeapMux:

   ```sh
   ./leapmux up
   ```

3. Answer the two questions. Type `y` at the second one, because Enter alone cancels the start.
4. Open `http://127.0.0.1:4327` in your browser, and set a password.

LeapMux starts from this folder each time, so keep the folder. To stop LeapMux, run `./leapmux down`.
{{< /tab >}}
{{< tab name="Windows" >}}
1. In the folder of the download, extract the archive, and go to its folder:

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. Start LeapMux:

   ```powershell
   .\leapmux.exe up
   ```

3. Answer the two questions. Type `y` at the second one, because Enter alone cancels the start. LeapMux also asks for the password of your Windows account, because Windows needs it to start LeapMux in the background.
4. Open `http://127.0.0.1:4327` in your browser, and set a password.

LeapMux starts from this folder each time, so keep the folder. To stop LeapMux, run `.\leapmux.exe down`.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
On a computer without a browser, you can download the archive with the GitHub CLI. List the releases first:

```sh
gh release list --repo leapmux/leapmux
```

Then download the archive of one release. Replace `<tag>` with a tag of the list:

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

For another system, end the pattern with `linux_arm64.tar.gz`, `darwin_arm64.tar.gz`, or `windows_amd64.zip`.
{{< /tab >}}
{{< /tabs >}}

## Run in a container

This command runs LeapMux in one container, for this computer only:

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

Open `http://127.0.0.1:4327`, and create the administrator account. The first person who opens a new installation gets this account, so create it before you let other computers connect.

The image holds no coding agent, so LeapMux shows "No agents available" until you add one. [Run in a Container](/docs/self-hosting/containers/) explains how, and it covers updates, the user of the container, and a server for a team.

## Next steps

- [Quick Start](/docs/getting-started/quick-start/): run two agents side by side in about five minutes.
- [Install LeapMux](/docs/getting-started/installation/): see the requirements, the first launch, and how to update and remove LeapMux.
- [Supported agents](/agents/): see what works with each of the {{< agent-provider-count >}} coding agents.
