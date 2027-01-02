---
title: "Install LeapMux"
description: "Install LeapMux Desktop or the leapmux command on macOS, Windows, and Linux. Check the requirements, open it for the first time, update it, and remove it."
type: docs
weight: 3
---

This page covers every way to install LeapMux on a computer. To install it and start your first agents right away, follow the [Quick Start](/docs/getting-started/quick-start/).

- **LeapMux Desktop:** an app with a window of its own. Choose it for the computer that you work at.
- **The `leapmux` command:** LeapMux runs in the background, and you use it in a web browser. Choose it for a server, or for a computer where agents must run without an open app.

Both show the same interface. [Choose a Setup](/docs/getting-started/choose-a-setup/) compares them.

## Requirements

| System | LeapMux Desktop | The `leapmux` command |
| --- | --- | --- |
| macOS on Apple silicon | Yes | Yes |
| macOS on Intel | No | Only as a [build from source](#other-ways-to-install) |
| Windows on x64 | Yes | Yes |
| Linux on x64 or ARM64 | Yes | Yes |

You also need:

- At least one [supported coding agent](/agents/) that is installed and signed in on the computer that runs it. LeapMux installs no agent. On Windows, install the agent in Windows itself, because LeapMux does not find an agent that is only in WSL.
- Git, if you want to give each agent its own worktree.

## Install LeapMux Desktop

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Download the `.dmg` file](/download/#macos) and open it.
2. Drag **LeapMux Desktop** into the Applications folder.

With [Homebrew](https://brew.sh/), run this command instead:

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Download the `.msi` file](/download/#windows).
2. The installer has no code signature. To check the file before you run it, open PowerShell in the folder of the download, and calculate its SHA-256 checksum:

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   The value under `Hash` must be the same as the checksum on the [download page](/download/#windows). The letter case does not matter.
3. Run the file. It installs LeapMux for your account, without administrator rights. If Windows warns about an unknown publisher, click "More info" and then "Run anyway".

The installer also adds the `leapmux` command to your `PATH`.
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop needs version 2.39 or later of glibc, the C library of the system. Ubuntu 24.04, Debian 13, and later versions have it. To see the glibc version of your system, run `ldd --version`. On an older system, [install the `leapmux` command](#install-the-leapmux-command) instead, and use LeapMux in your web browser. The command does not need glibc.

Two packages exist, and you can [download both](/download/#linux):

- **`.deb`, for Debian and Ubuntu:** This package also installs the `leapmux` command. In the folder of the download, run:

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`, for other distributions:** One file that runs without an installation. In the folder of the download, run:

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  If the AppImage reports that it finds no `fusermount`, add the option `--appimage-extract-and-run` to the second command.

The AppImage does not hold the `leapmux` command. Your agents work, but they cannot start or message other agents, and the [Agent Skills](/docs/cli/agent-skills/) do not work. To get these features, also [install the `leapmux` command](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## Open LeapMux Desktop for the first time

{{< screenshot src="launcher-view" alt="The start screen of LeapMux Desktop with the cards Solo and Distributed" caption="The start screen. Solo runs everything on this computer." >}}

Click **Solo** to start on this computer. On macOS, if the app asks for access, [grant Full Disk Access](/docs/getting-started/operating-system-permissions/#full-disk-access) to **LeapMux Desktop**. You can also turn on **Computer Use**. Click **Launch** to restart the app once.

To use the Hub of your team, click **Distributed**. Enter the **Hub URL** and click **Connect**. Click **Back** or press `Escape` to change your choice.

LeapMux remembers your choice. To change it later, open the **Menu** button at the top left, and select **Switch Mode…**.

On macOS, the app does not install the `leapmux` command for your own terminal. To add it, open **Preferences → Developer Tools**, and turn on the switch **Terminal**. [Set Up Developer Tools](/docs/cli/developer-tools/) explains these tools.

## Install the `leapmux` command

On macOS and Linux, the install script downloads the program, checks its SHA-256 checksum, and installs `leapmux` and its short name `lmx` into `~/.local/bin`. On macOS, both commands point into `LeapMux Service.app` in that folder. An update replaces a plain command with a link. The app includes LeapMux Computer Use. On Linux, the installer puts `leapmux-computer-use` beside the commands:

{{< install-command kind="install-script" >}}

You can [read the script](/install.sh) before you run it. Three variables change what it does. Set them for `sh`, as in `curl … | LEAPMUX_CHANNEL=prerelease sh`:

- `LEAPMUX_INSTALL_DIR` gives another folder for the program.
- `LEAPMUX_CHANNEL` selects `stable` or `prerelease`. Without it, the script installs the newest stable release, or the newest pre-release while no stable release exists.
- `LEAPMUX_VERSION` installs one release: a version such as `1.2.3`, or the tag of a pre-release such as `prerelease-20261222-083440`. Look for it in the [list of releases](https://github.com/leapmux/leapmux/releases). Only the three newest pre-releases stay available. Do not combine it with `LEAPMUX_CHANNEL`.

With [Homebrew](https://brew.sh/), run this command instead:

{{< install-command kind="homebrew-cli" >}}

On Windows, or without a script, [use an archive](/download/#install-from-an-archive).

Check the installation:

```sh
leapmux --version
```

Then start LeapMux, and answer its two questions:

```sh
leapmux up
```

[Quick Start](/docs/getting-started/quick-start/#install-and-open-leapmux) explains the questions and the first visit in the browser. For a server that several people use, continue with [Choose a Setup](/docs/getting-started/choose-a-setup/#a-team).

## Update

{{< tip-of-the-day >}}
LeapMux Desktop does not update itself. Download the new installer, or run `brew upgrade` if you installed it with Homebrew.
{{< /tip-of-the-day >}}

{{< tip-of-the-day >}}
After you update the `leapmux` command, run `leapmux down` and `leapmux up`. The old version runs until you restart it.
{{< /tip-of-the-day >}}

LeapMux does not update itself. An update stops the agents that work at that moment. Your workspaces and conversations normally stay.

{{< callout type="warning" >}}
LeapMux is pre-release software, and a new version can fail to read the database of the old one. If you need your conversations, quit LeapMux or run `leapmux down`, and copy the folder `~/.local/share/leapmux/solo` before the update. On Windows, the folder is `%LOCALAPPDATA%\leapmux\data\solo`.
{{< /callout >}}

- **LeapMux Desktop:** Quit the app, download the newest installer, and install it over the old version. With Homebrew, run `brew upgrade`.
- **The `leapmux` command:** Run the install script again, or run `brew upgrade`. Then restart LeapMux, because the old version still runs:

  ```sh
  leapmux down
  leapmux up
  ```

For a server, read [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) first. It explains the backup, the order of the machines, and how to go back to the old version.

A Homebrew package belongs to one release channel. A package with the suffix `@prerelease` gets only pre-releases. To change to the stable channel, uninstall that package before you install the other one.

## Remove

1. Remove what LeapMux stored outside its own folders:
   - **Developer Tools:** In **Preferences → Developer Tools**, turn off **Terminal** and **Coding agents**.
   - **Start at login:** In LeapMux Desktop, open **Preferences → Desktop**, and turn off **Start at login**. If you use the same account on other computers, choose **Override on This Device** beside the setting first. The other computers then keep it.
   - **Saved SSH passwords and passphrases:** In the password store of your operating system, such as the macOS Keychain, delete the entries of `LeapMux SSH Credentials`.
2. If you use `leapmux up`, stop LeapMux and remove its background service:

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. Quit LeapMux Desktop, and remove the program:
   - **macOS:** Move **LeapMux Desktop** to the Trash. If you enabled Computer Use, each Worker keeps its copy of **LeapMux Computer Use** in its data directory. To remove only that copy, delete `LeapMux Computer Use.app` there. In solo mode, the default Worker directory is `~/.local/share/leapmux/solo/worker`. To revoke access, turn off [both permissions](/docs/getting-started/operating-system-permissions/#computer-use) in System Settings.
   - **Windows:** Uninstall **LeapMux Desktop** in the Windows settings.
   - **Debian and Ubuntu:** Run `sudo apt remove leapmux-desktop`.
   - **`.AppImage`:** Delete the file.
   - **Install script:** In `~/.local/bin`, delete `leapmux` and `lmx`. On macOS, also remove `LeapMux Service.app`. On Linux, also delete `leapmux-computer-use`.
   - **Homebrew:** Run `brew uninstall` with the name of the package. Removing one Mac package leaves the other and their shared data in place.
4. To delete your workspaces, conversations, and logs also, delete the data folders. You cannot undo this step.
   - **macOS and Linux:** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux`, and `~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux` and `%LOCALAPPDATA%\leapmux`

   To delete only the logs of LeapMux Desktop, delete the folder `desktop/logs` in `~/.local/state/leapmux`, or in `%LOCALAPPDATA%\leapmux\state` on Windows.
5. The window of LeapMux Desktop keeps a copy of messages and code that you viewed. Delete these folders also:
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop` and `~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

If you used LeapMux in a web browser, clear the site data of its address in that browser.

The worktrees that LeapMux created are normal git worktrees. They stay on your disk until you delete them.

## Other ways to install

- **Container:** [Run in a Container](/docs/self-hosting/containers/) shows the images for a server. An image holds no coding agent, so you must add one.
- **Build from source:** [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) lists the tools and the build commands.

## If something goes wrong

- **The start screen does not let you continue, or the app does not open:** See [Fix LeapMux Desktop Problems](/docs/troubleshooting/desktop-app/).
- **Your terminal does not find `leapmux`:** Open a new terminal window. If it still fails, add the folder that the install script printed to your `PATH`.
- **`leapmux up` does not start:** See [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/).
