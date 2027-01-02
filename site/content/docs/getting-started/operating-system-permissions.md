---
title: "Operating System Permissions"
description: "Give LeapMux the file and desktop access it needs on macOS, Linux, or Windows. Check which program needs access and what to do for a background service."
type: docs
weight: 7
---

Grant permissions on the computer that runs your agents. A computer that only shows a remote workspace needs none of these permissions.

| System | Files | Computer Use, if you turn it on | Background service |
| --- | --- | --- | --- |
| [macOS](#macos) | Full Disk Access for the program that runs the Worker | Screen recording and control of all apps for LeapMux Computer Use | Grant file access to LeapMux Service before you rely on boot startup. |
| [Linux](#linux) | The account needs access to the files. | Only the physical X11 desktop needs access to the keyboard. | Login startup uses your account. Boot startup needs `sudo` to install. |
| [Windows](#windows) | Usually no extra permission | Use a signed-in desktop. No extra permission normally applies. | Login uses your desktop. Boot needs a password and has no desktop. |

A Hub alone runs no agents. It needs no access to their files or screens.

## macOS

Only grant access to the program that needs it. Full Disk Access lets that program and the agents and shells it starts read and change protected files across your Mac.

- Choose **LeapMux Desktop** for **Solo** or a local Worker in distributed mode.
- Choose **LeapMux Service** for a Worker that you run with the `leapmux` command as a service. If you use both programs to run agents, each needs its own grant.
- Give the two optional desktop permissions only to **LeapMux Computer Use**. An agent with control can answer system and password prompts.

### Two similar dialogs

Full Disk Access keeps its name. On macOS 27.3 and later, Accessibility appears as System & App Protection Override for LeapMux Computer Use. Neither permission includes the other.

| Permission | Program | First choice | Final button |
| --- | --- | --- | --- |
| Full Disk Access | LeapMux Desktop or LeapMux Service | **Bypass System Protections** | **Turn On Full Disk Access** |
| System & App Protection Override | LeapMux Computer Use | **Override System Protections** | **Allow System & App Protection Override** |

[Apple explains the warnings](https://support.apple.com/en-us/149699). On macOS 27.0 to 27.2, the control permission is called Device Control and Data Access. On earlier versions, open Accessibility. On a managed Mac, your administrator can control these settings.

### Full Disk Access

In LeapMux Desktop, click **Solo**. If the start screen asks for permission, click **Open System Settings**. For a service, use the path that the command prints. Both open Privacy & Security.

1. Open **Full Disk Access** and click **+**.
2. In Applications, choose **LeapMux Desktop**. For the service, press `⇧⌘G` instead, enter the printed path, and press `Return`. Click **Add**.
3. Click **Bypass System Protections**, not **Choose Folders**.

{{< screenshot src="settings-fda-choice" alt="The file access dialog with Bypass System Protections and Choose Folders." >}}

4. Read all three warnings. Scroll down to see them all. Click **OK** beside each warning, then **Turn On Full Disk Access**.

{{< screenshot src="settings-fda-warnings" alt="The three warnings before you turn on Full Disk Access." >}}

Enter your Mac password and press `Return`. If macOS asks when to quit, click **Quit Later**. Check that the switch is on.

{{< screenshot src="settings-fda-granted" alt="Full Disk Access turned on for LeapMux Desktop." >}}

If you clicked **Choose Folders**, click **Done** in Files & Folders. Click **Back** once to return to Full Disk Access. Click **+** and add the program again.

On the start screen, you can also turn on **Computer Use** before you click **Launch**. LeapMux Desktop restarts once when you launch it. If you clicked **Quit Now**, open LeapMux Desktop again. With Full Disk Access, **Solo** starts directly.

For the local Worker in distributed mode, quit LeapMux Desktop after granting file access and open it again.

### Computer Use

Both macOS downloads include LeapMux Computer Use. If you use only the command, accept the offer during service setup or [turn on Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on) in a local terminal.

Each Worker runs the helper that came with its own package. The Worker copies the app into its data directory. If you switch between LeapMux Desktop and the service in the same directory, the next Worker updates that copy to match its package. Both copies share the same entries in System Settings.

#### Record the screen

1. In the macOS dialog, click **Open System Settings**. If the dialog does not appear, open **Privacy & Security → Screen & System Audio Recording**. Older versions call this Screen Recording.

{{< screenshot src="settings-dialog" alt="The screen recording request from LeapMux Computer Use." >}}

2. Turn on **LeapMux Computer Use**. Enter your Mac password if macOS asks and press `Return`.

3. Choose **Quit & Reopen** if macOS asks.

Click **Allow** when macOS asks for direct access to the screen. To check this permission, LeapMux Computer Use captures one image and discards it immediately. macOS can ask once for each Worker and again after about a month. Click **Allow** or let the agent with control do it.

#### Control all apps

1. In Privacy & Security, open **System & App Protection Override**.

2. Click **+**. Under **Recently Requested**, choose **LeapMux Computer Use**. Its icon shows a screen and a spark. LeapMux Desktop can appear here too.

{{< screenshot src="settings-recent" alt="LeapMux Computer Use under Recently Requested." >}}

3. Click **Override System Protections**, not **Choose Apps**. If you chose individual apps, select LeapMux Computer Use and click **−**. Start again at step 2.

{{< screenshot src="settings-choice" alt="Choose Override System Protections to control all apps." >}}

4. Read all five warnings. Scroll down and click **OK** beside each one.
5. Click **Allow System & App Protection Override**. Enter your Mac password and press `Return`.

Check that the entry says **Control your entire Mac and all apps**. Run `leapmux daemon worker computer check` with the Worker running. Look for `Physical mode: available`.

If either list has no entry, run `leapmux daemon worker computer check`. Add `/LeapMux Computer Use.app` to the printed Worker data directory. Click **+** and select **Choose App…** if a menu appears. Press `⇧⌘G`, enter the path and press `Return`. Click **Add**. In solo mode, the default is `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`.

## Linux

Choose login startup if the Worker needs your desktop, keyring, or audio. On Fedora, the Worker can reach your home files at login and at boot without an extra permission. At boot, the Worker has no desktop session or user bus. A connection to the keyring at login does not unlock it.

A virtual desktop uses Sway or Xvfb. It needs no access to the physical keyboard. For the physical desktop, run the Worker in the signed-in user's X11 session. Install Pango with Cairo for the control indicator. LeapMux cannot control a physical Wayland desktop.

LeapMux Computer Use reads the keyboard for the [stop shortcut](/docs/workspace/computer/#stop-control-at-the-machine). Membership in the `input` group lets programs that run as that account read keyboard input in other applications. Only if the Worker cannot read a keyboard, ask the administrator to add its account to that group.

Run `leapmux daemon worker computer check` locally to see the command for your account. Sign out of every session and sign back in. For boot startup, restart the computer. Run the check again and look for `Physical mode: available`. An SSH shell can have no display even when the running Worker has one. Use the result from the running Worker.

### Browser tabs on Ubuntu

Chrome for Testing uses an AppArmor profile for its sandbox. The profile also lets any other program at a matching path in the LeapMux browser directory create user namespaces. Restrict write access to that directory.

The LeapMux Desktop `.deb` installs the default profile. For other installations, run `leapmux daemon worker browser setup` as the Worker account. If you used `browser install --dir`, pass the same directory to `browser setup --dir`. Review the commands before approving them. If you decline or run without a terminal, setup prints the commands.

Removing the `.deb` also removes the shared default profile, even if the command installed it first. Run setup again if a remaining Worker still needs it.

Removing the profile can prevent the browser from starting. To remove the exception, run these commands in order. For a custom directory, replace the path in both commands with the one that setup printed.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

See [Browser Support on a Worker](/docs/self-hosting/worker-browser/) for the other requirements.

### SELinux at boot

On Fedora, a login service can start from a home folder when you have a graphical session. If you need boot startup and the service fails with `203/EXEC`, check the SELinux audit log. If SELinux blocked execution from the home folder, install a trusted copy outside it.

Both methods replace `/usr/local/bin/leapmux`. Check the source and destination before you run the commands.

For the install script, use the same commands for installation and updates.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

For Homebrew, repeat this copy after each upgrade.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

Use `/usr/local/bin/leapmux` for `enable`, `start` and `restart` with the same options.

## Windows

For Computer Use, choose login startup so the Worker runs in your signed-in desktop session. For solo mode, run `leapmux up --startup=login`. For a registered Worker, run `leapmux daemon worker start --startup=login`. Login startup needs neither an account password nor administrator approval.

You can also open LeapMux Desktop or run a foreground Worker in your signed-in session. To run it in the foreground, leave the terminal open.

- For solo mode, run `leapmux daemon solo run`.
- For a registered Worker, run `leapmux daemon worker run`.

{{< callout type="warning" >}}
When you approve boot startup, Windows grants the selected account the **Log on as a service** right. The account keeps this right after you remove the service.

If you approve boot startup for someone else, Windows runs that person’s copy of LeapMux with full administrator rights during setup. Approve the request only if you trust that person and their copy of LeapMux.
{{< /callout >}}

Choose boot startup for unattended work. It needs your account password and administrator approval. The Windows service runs in Session 0, which has no interactive desktop. A permission change cannot give it one.

If Windows Security blocks a write, open **Protection history → Protected folder access blocked**. Check **App or process blocked**. Only allow a program that you trust. Choose **Actions → Allow on device** and confirm. Allowing LeapMux does not allow a separate program that an agent runs.

When a Hub listens beyond this computer, Windows Security can ask for network access. For local use, click **Cancel**. For remote use, check the program and networks under “Show more”. Allow only the networks that you need.
