---
title: "Browser Support on a Worker"
description: "Prepare a machine for browser tabs: which browser a Worker runs, what each platform and container needs, what a page can reach, and the limits you can set."
type: docs
weight: 8
---

A [browser tab](/docs/workspace/browser/) needs a browser on its Worker. The Worker downloads one when somebody opens the first browser tab, so on macOS and on Windows (x64) you have nothing to do. On Linux, the browser also needs system libraries, and a container needs an image with a browser. This page shows how to prepare such a machine, what a page can reach, and how to set limits.

## Which browser runs

The Worker runs one of these browsers:

1. The browser that you set with `--browser-executable <path>`.
2. Otherwise, one fixed version of Chrome for Testing. The Worker downloads it (about 200 MB), checks it against a known SHA-256 checksum, and keeps it in `~/.cache/leapmux/browser/chrome/`. On Windows, the directory is `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

The Worker never chooses an installed copy of Chrome, Chromium, or Edge automatically. Chrome for Testing is a separate application, and the policies that your organization sets for Chrome do not apply to it.

## Prepare the machine

| Platform | Preparation |
| --- | --- |
| macOS, and Windows on x64 | Nothing |
| Debian and Ubuntu (x64 or arm64) | Follow the steps below |
| Another Linux with glibc, such as Fedora | Install the dependencies of the Chromium package of the distribution |
| Alpine Linux | Run `apk add chromium`, then set `--browser-executable /usr/bin/chromium` |
| A container | Use a `-browser` image, see [Containers](#containers) |
| Any other platform | Install Chromium or Chrome, then set `--browser-executable <path>` |

On Debian and Ubuntu, open a terminal on the Worker machine as the account that runs the Worker. Run this command to download Chrome for Testing, install missing libraries, set up its sandbox and check that it starts.

```sh
leapmux daemon worker browser setup
```

When the Browser tab shows a setup command, click **Run in Terminal** to run it on the Worker, or click **Copy** to run it yourself. The terminal opens in a floating window beside the tab, and the tab checks again automatically when the command finishes. On a phone, the terminal opens in the same tile, and the tab checks again when you return.

Review the system changes before answering **Yes**. If you decline or run without a terminal, setup prints the commands for you to run. Run setup again to check the result. A successful check prints the browser version.

If you used `browser install --dir <path>`, give `browser setup --dir` the same directory. Set `--browser-executable` to the executable that setup prints. Without `--dir`, setup checks an explicitly configured browser without replacing it.

### The sandbox on Ubuntu 23.10 and later

Ubuntu can restrict the user namespaces that Chrome needs for its sandbox. The LeapMux Desktop `.deb` installs the default AppArmor profile on systems with this restriction. For other installations or a custom cache, run `leapmux daemon worker browser setup` on the Worker machine.

The profile lets Chrome for Testing and any other program at a matching path in the LeapMux browser directory create user namespaces. See [Browser tabs on Ubuntu](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu) for the removal commands and what happens when you remove the `.deb`.

### Other ways to run the browser

**Use an installed Google Chrome or Chromium first.** This keeps the sandbox on. LeapMux tests a specific version of Chrome for Testing. Your installed version can differ. LeapMux needs Chrome or Chromium, so Firefox does not work, and we have not tested the Chromium snap.

1. Find the executable on the Worker machine. On Ubuntu 24.04 and 26.04, we recommend Google Chrome from its package. Its sandbox works without the LeapMux AppArmor profile.
2. Add the path to the config file in the table below. For example, use `browser_executable: /opt/google/chrome/chrome`.
3. Restart as shown in the table and open the Browser tab again.

**Without the sandbox**

{{< callout type="warning" >}}
Without the sandbox, a harmful page can use a browser bug to run commands as the Worker account. It can then read that account’s code and credentials. Turn the sandbox off only in a container or where the sandbox cannot run.
{{< /callout >}}

Add `browser_no_sandbox: true` to the file for your setup. For a container, use the environment variable instead.

| Setup | Config file or environment variable | How to restart |
| --- | --- | --- |
| Worker service | `~/.config/leapmux/worker/worker.yaml` | Run `leapmux daemon worker restart`. |
| Solo service started with `leapmux up` | `~/.config/leapmux/solo/solo.yaml` | Run `leapmux daemon solo restart`. |
| LeapMux Desktop in solo mode | `~/.config/leapmux/solo/solo.yaml` | Choose **Quit LeapMux** from the tray or menu bar icon, then reopen LeapMux Desktop. Closing the window can leave the Worker running. |
| Container | `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true` for a Worker or `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` for solo mode | Recreate the container with the new variable. |

On Windows, replace `~/.config` with `%APPDATA%`. See [Configuration](/docs/self-hosting/configuration/) for custom paths.

For a service, you can skip the file and run `leapmux daemon worker restart --browser-no-sandbox` or `leapmux daemon solo restart --browser-no-sandbox`. The service saves the flag, which takes precedence over the file. To restore the sandbox, restart with `--browser-no-sandbox=false`.

The local Worker of LeapMux Desktop in distributed mode has neither setting. On Ubuntu, run `leapmux daemon worker browser setup` on this machine and return to the Browser tab.

### Containers

Use an image of LeapMux whose tag ends in `-browser`. It holds a browser, its libraries, and fonts for Chinese, Japanese, Korean, and emoji. A default container cannot run the sandbox of a browser, so this image turns the sandbox off. A harmful page can then reach everything in the container. See [Run in a Container](/docs/self-hosting/containers/).

In your own image, install a browser and run the Worker with `--browser-no-sandbox`.

## Set an option

Set each option as a flag of `leapmux daemon worker start`, as a key of the config file, or as an environment variable. Then restart the Worker. The bundled Worker of solo mode reads the same keys from `solo.yaml`. [Configuration Reference](/docs/self-hosting/configuration-reference/) lists every form and default.

| You want to | Option |
| --- | --- |
| Turn browser tabs off on this Worker | `--browser-enabled=false` |
| Forbid the download of the browser | `--browser-download=false` |
| Run another browser | `--browser-executable <path>` |
| Keep an unused browser running longer than 15 minutes | `--browser-idle-timeout 4h` |
| Allow more or fewer than 16 browser tabs | `--browser-max-sessions 32` |
| Never offer a browser window on this Mac | `--browser-window off` |

In distributed mode, the Worker that LeapMux Desktop runs on your computer uses the defaults. It has no options for the browser.

## What a page can reach

A page reaches what its Worker reaches, because each connection starts on the Worker:

- **Allowed:** `localhost` of the Worker, the private network of the Worker, and the internet.
- **Refused:** link-local addresses, which include the metadata address of cloud providers (`169.254.169.254`), the names of these metadata services, and multicast addresses.

A page can therefore open an internal service that has no sign-in. Put a Worker in a network where the agents and their pages may use everything that they can reach.

Three more rules apply to each browser tab:

- **A name keeps its kind of address.** When a public name later points to `localhost` or to the private network, the Worker refuses the connection. This stops an attack that is known as DNS rebinding.
- **No UDP:** The browser uses neither QUIC nor UDP connections for WebRTC.
- **No traffic of its own:** The Worker turns off the requests that Chrome for Testing makes to Google by itself.

### Behind an HTTP proxy

The browser uses the proxy in the `HTTPS_PROXY` or `HTTP_PROXY` variable of the Worker. It uses the proxy for every host except `localhost` and the addresses of the Worker itself. List the hosts of your private network in `NO_PROXY` to reach them directly.

The proxy, not the Worker, looks up the address of each name. The Worker cannot check these addresses, so configure the proxy to refuse the hosts that a page must not reach.

### The network of another Worker

A user can run the browser on one Worker and send its connections from another Worker of the same user. The other Worker then applies the rules of this section. It needs no browser, and `--browser-enabled=false` on it does not prevent this use. To prevent it, [turn off the access of your other Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) on that Worker.

## What a browser uses

One shared browser serves all ephemeral browser tabs of a Worker. Each active persistent profile runs its own isolated Chromium process with a dedicated `--user-data-dir` below the Worker's data directory. A browser process starts when somebody opens a tab, and it stops after 15 minutes without a tab in use. As a rough value, 16 tabs use about 1.3 GB of memory.

- **The number of tabs:** The Worker allows 16 browser tabs. It counts a tab from its first use after the Worker starts until the tab closes, also when its browser stopped.
- **Persistent profiles:** Profile directories live below the Worker's data directory and survive browser idle stops, crashes, and Worker restarts. LeapMux deletes a profile directory only when you delete the profile. Persistent profile tabs keep the exact same network, upload, navigation, and turn-taking protections as ephemeral tabs.
- **Recordings:** All recordings of a Worker use at most 500 MB. You cannot change this limit.
- **Files of a tab:** The downloads and the recordings of a tab stay in the data directory of the Worker until the tab closes, also after a restart.

After a crash, the browser starts again only when somebody uses a tab.

## The browser window on a Mac

On macOS, a user can show a page in a window on the display of the machine. The setting `--browser-window` has three values:

- `auto`, the default, offers the window for LeapMux Desktop and for the solo and dev modes, but not for a standalone Worker.
- `on` offers it for each Worker.
- `off` never offers it.

On Linux and Windows, the browser has no window with any value. On a Mac without a signed-in display, such as one that you reach only over SSH, the browser runs without a window.

## If something goes wrong

A browser tab shows **This Worker cannot run a browser** with the reason. The most frequent reasons are:

- **“Chrome for Testing needs libraries that this system lacks”:** Run the command in the tab, or follow [Prepare the machine](#prepare-the-machine).
- **A text about AppArmor and `kernel.apparmor_restrict_unprivileged_userns=1`:** See [The sandbox on Ubuntu 23.10 and later](#the-sandbox-on-ubuntu-2310-and-later).
- **“The browser refuses to run as root with its sandbox”:** Run the Worker as a user other than `root`.
- **“No browser is installed”:** Run `leapmux daemon worker browser install`, or set `--browser-executable`.
- **The New Browser button is disabled:** Point at it to read the reason. LeapMux disables it only when no online Worker can run a browser.

The Browser tab checks again when you return. If you kept it open, click **Check Again**.

## Related

- [Browser Tabs](/docs/workspace/browser/): how a person uses them.
- [Let an Agent Use the Browser](/docs/cli/agent-browser/): what an agent can read and do.
- [Trust Model](/docs/security/trust-model/): what an agent on a machine can reach.
