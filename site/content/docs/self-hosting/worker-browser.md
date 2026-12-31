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

The Worker never runs a Chrome, Chromium, or Edge that it finds on the machine. Chrome for Testing is a separate application, and the policies that your organization sets for Chrome do not apply to it.

## Prepare the machine

| Platform | Preparation |
| --- | --- |
| macOS, and Windows on x64 | Nothing |
| Debian and Ubuntu (x64 or arm64) | Follow the steps below |
| Another Linux with glibc, such as Fedora | Install the dependencies of the Chromium package of the distribution |
| Alpine Linux | Run `apk add chromium`, then set `--browser-executable /usr/bin/chromium` |
| A container | Use a `-browser` image, see [Containers](#containers) |
| Any other platform | Install Chromium or Chrome, then set `--browser-executable <path>` |

On Debian and Ubuntu, run these commands on the machine of the Worker, as the user that runs the Worker:

1. Download the browser now, because the next step reads its list of libraries.

   ```sh
   leapmux daemon worker browser install
   ```

2. Install the libraries that it needs. This command needs `sudo`.

   ```sh
   sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps)
   ```

3. Start the browser once, as the Worker does. The command prints the version of the browser, or the reason why it cannot start.

   ```sh
   leapmux daemon worker browser check
   ```

4. When the check reports a problem with the sandbox, continue with the next section.

If you install the browser in another directory with `install --dir <path>`, also give the path that the command prints to `--browser-executable`. The Worker does not find the browser there by itself.

### The sandbox on Ubuntu 23.10 and later

A browser runs each page in a sandbox, so that a harmful page cannot reach the rest of the machine. Ubuntu 23.10 and later block this sandbox for a browser that does not come from a package (`kernel.apparmor_restrict_unprivileged_userns=1`). The browser then does not start.

Allow the sandbox with an AppArmor profile for the browser. The guide of Chromium, [AppArmor User Namespace Restrictions](https://chromium.googlesource.com/chromium/src/+/main/docs/security/apparmor-userns-restrictions.md), describes the profile. The path of the browser contains its version, so write the profile for all versions below `~/.cache/leapmux/browser/chrome/`.

{{< callout type="warning" >}}
**Do not turn the sandbox off to save the work.** Without the sandbox, a harmful page can use a bug of the browser to run commands as the user of the Worker. It can then read the code and the credentials of that user. Use `--browser-no-sandbox` only in a container, or where the sandbox cannot run.
{{< /callout >}}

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

- **“Chrome for Testing needs libraries that this system lacks”:** Run the command in the tab, or step 2 of [Prepare the machine](#prepare-the-machine).
- **A text about AppArmor and `kernel.apparmor_restrict_unprivileged_userns=1`:** See [The sandbox on Ubuntu 23.10 and later](#the-sandbox-on-ubuntu-2310-and-later).
- **“The browser refuses to run as root with its sandbox”:** Run the Worker as a user other than `root`.
- **“No browser is installed, and --browser-download=false forbids the download”:** Run `leapmux daemon worker browser install`, or set `--browser-executable`.
- **The New Browser button is disabled:** Point at it to read the reason. LeapMux disables it only when no online Worker can run a browser.

After you correct the cause, click **Check Again** in the tab.

## Related

- [Browser Tabs](/docs/workspace/browser/): how a person uses them.
- [Let an Agent Use the Browser](/docs/cli/agent-browser/): what an agent can read and do.
- [Trust Model](/docs/security/trust-model/): what an agent on a machine can reach.
