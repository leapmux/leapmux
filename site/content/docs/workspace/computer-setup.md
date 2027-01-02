---
title: "Set Up Computer Use"
description: "Install the companion program, grant the permissions, and turn Computer Use on for a Worker, so that you and your agents can open its desktop in a tab."
type: docs
weight: 11
---

This page prepares a Worker machine for [Computer tabs](/docs/workspace/computer/). Set it up once on each machine that runs a Worker.

Computer Use is off by default on every Worker. Only a command on the Worker machine or a change in LeapMux Desktop can turn it on.

## What you need

Computer Use needs a second program on the Worker machine, **LeapMux Computer Use**. This companion captures the screen and enters the input. The desktop and command downloads both contain it. The container image does not.

- **macOS:** You need macOS 14 or later, and [two permissions](/docs/getting-started/operating-system-permissions/#computer-use) for LeapMux Computer Use.
- **Windows:** Run the Worker in the desktop session of the signed-in user. Use [login startup](/docs/getting-started/operating-system-permissions/#windows) for a background Worker.
- **Linux:** For an isolated desktop, install `sway` or `Xvfb`. For the desktop of the signed-in user, you need an X11 session and Pango with Cairo to draw the control indicator. The [stop shortcut](/docs/getting-started/operating-system-permissions/#linux) needs permission to read a keyboard. LeapMux Computer Use needs version 2.39 or later of glibc, as in Ubuntu 24.04 and Debian 13.

LeapMux never installs a service with higher rights, and it never switches to the session of another user.

A Worker that LeapMux starts over SSH gets only the `leapmux` program. To use Computer Use on a Mac without LeapMux Desktop, install the [complete command package](/docs/getting-started/installation/#install-the-leapmux-command) and run its Worker. On Linux, install the package on that machine and run:

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### Permissions for macOS

Follow [the macOS steps](/docs/getting-started/operating-system-permissions/#computer-use) for **LeapMux Computer Use**. Then run `leapmux daemon worker computer check` while the Worker runs.

### Programs for Linux

Each of these programs adds one function. The rest of the Computer tab also works without it.

| Program | Desktop | Function |
| --- | --- | --- |
| `wmctrl` | X11 and `Xvfb` | Moves, resizes, focuses, and closes windows |
| `xclip` | X11 and `Xvfb` | Uses the clipboard |
| `parec` | X11 | Plays the sound of the desktop |
| `wl-copy`, `wl-paste` | `sway` | Uses the clipboard |
| `Xwayland` | `sway` | Runs X11 applications |
| `gtk-launch` | Each desktop | Opens an installed application |
| `dbus-daemon`, and the package `at-spi2-core` | `sway` and `Xvfb` | Reads the buttons and the fields of applications |

A snap does not start on a virtual desktop. On Ubuntu, Firefox and Chromium are snaps, so install another browser package for a virtual desktop, such as Google Chrome.

On a physical desktop, start Qt applications with the variable `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`. Without it, agents can read the buttons and the fields of these applications only while a screen reader runs.

## Turn Computer Use on

Computer Use has two modes. In the mode `observe`, you and your agents can view the desktop, take screenshots, and read its text. In the mode `control`, you and your agents can also use the mouse and the keyboard.

{{< callout type="warning" >}}
**The mode `control` gives your agents the desktop.** An agent that has control can use each open application with your sign-ins. It can also answer password and administrator prompts of the system. When it knows your password, it can unlock the screen. Enable this mode only on a machine where you accept that.
{{< /callout >}}

In the launcher or the Computer tab, review the command and click **Run in Terminal** to run it on this Worker, or click **Copy** to run it yourself. The terminal opens in a floating window beside the page, and the page checks again automatically when the command finishes. On a phone, the terminal opens in the same tile.

To choose a mode in a shell on the Worker machine, run one of these commands:

```bash
# View and control the desktop
leapmux daemon worker computer enable --mode control

# Or only view it, take screenshots, and read its text
leapmux daemon worker computer enable --mode observe
```

The command changes the policy of the Worker that runs on this machine, and prints the data directory of that Worker. If more than one Worker runs, the command changes nothing and lists them. Run it again with the `--data-dir` of the Worker that you mean.

Add `--data-dir` to each `leapmux daemon worker computer` command on this page, for a stopped Worker with its own data directory, or for a Worker that runs with another `XDG_STATE_HOME`. Without it, the command can change another Worker.

Check the policy, the companion, and what is missing:

```bash
leapmux daemon worker computer check
```

If the Worker runs, this command shows what the Worker reports. Otherwise, it shows what a Worker would find that starts from this shell. A Worker that starts in another way can have another result.

Check the permissions and the video encoders of your online Workers, from any machine:

```bash
leapmux doctor --computer
```

You can now [open a Computer tab](/docs/workspace/computer/#open-a-computer-tab). When something is still missing, the tab shows it:

{{< screenshot src="computer-setup-card" alt="The card macOS Computer Use setup in a Computer tab. LeapMux Computer Use is installed and runs, and it has the permission to record the screen. The permission to control all applications has a cross, and the text below it gives the steps." caption="Correct the problem in each line that has a cross, and click Check Again." >}}

## Turn Computer Use off

This command turns Computer Use off in every Worker that it finds on this machine, and ends the sessions immediately:

```bash
leapmux daemon worker computer disable
```

With `--data-dir`, it changes only the Worker with that data directory.

On macOS, disabling Computer Use leaves the copy of LeapMux Computer Use in the Worker data directory. It also leaves the permissions in System Settings. Turn them off there to revoke access.

When a Worker does not take the change, or when the command cannot find out which Workers run, the command still changes the other Workers. It then shows each problem, and exits with the code `1`. Computer Use can still be on in this case. Restart the Worker that failed. For a Worker that the output does not show, run the command again with its `--data-dir`.

## Video on a Linux Worker

LeapMux uses the hardware encoder of the machine (VA-API or NVENC). When the machine has none, the Worker downloads a pinned version of Cisco’s OpenH264 library. To stay on JPEG instead, forbid the download:

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

To allow the download again, use `--allow-openh264-download=true`. Without `--mode`, the command keeps the mode that you chose before.

## Related

- [Computer Tabs](/docs/workspace/computer/): open the desktop, share control, and record.
- [Your Machines (Workers)](/docs/machines/workers/): add another machine.
