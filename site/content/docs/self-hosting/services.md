---
title: "Run as a Service"
description: "Run LeapMux in the background on macOS, Linux, or Windows: start it at login or at boot, read its status and logs, change its settings, and move its data."
type: docs
weight: 3
---

`leapmux daemon <mode> start` installs LeapMux as a background service of your operating system and starts it. You can then close the terminal, and LeapMux continues to run. This page shows how to start, check, change, and move such a service.

The commands are the same for every [mode](/docs/self-hosting/run-modes/): `solo`, `hub`, `worker`, and `dev`. The examples use `hub`. For `solo`, `leapmux up` and `leapmux down` are short forms of `start` and `stop`. In a container, do not use these commands. See [Run in a Container](/docs/self-hosting/containers/).

## Start LeapMux

{{< callout type="warning" >}}
Do not put `sudo` in front of `leapmux`, and do not work as `root`. The service runs as the account that starts it. As `root`, every agent and every terminal has all rights on the machine. LeapMux calls `sudo` itself for the steps that need it.
{{< /callout >}}

{{< callout type="warning" >}}
When you approve boot startup, Windows grants the selected account the **Log on as a service** right. The account keeps this right after you remove the service.

If you approve boot startup for someone else, Windows runs that person’s copy of LeapMux with full administrator rights during setup. Approve the request only if you trust that person and their copy of LeapMux.
{{< /callout >}}

1. Log in as the account that owns your code or your Hub.
2. For a Worker, [register it](/docs/machines/outbound-worker/) first.
3. Start the mode:

   ```bash
   leapmux daemon hub start
   ```

4. Choose when LeapMux starts. The next section compares the two choices. Press `Enter` for the first one, or type `2`:

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   On a Linux server without a desktop, `Enter` chooses `2`, because the first choice does not work there.

5. LeapMux shows the service that it will install, with the account, the program, the config file, and the data directory. Type `y` to install it. `Enter` alone changes nothing.

The command waits until LeapMux is ready. It then prints `Hub started.`, the address to open, and the commands for this instance.

A Worker is ready before it reaches its Hub. `leapmux daemon worker status` shows the connection in a separate line.

## Choose login or boot startup

| | Login startup | Boot startup |
| --- | --- | --- |
| Choose it for | Your own computer | A server, or a computer that works while nobody is logged in |
| Starts | When you log in | When the computer starts |
| Stops | When your last login session ends | When the computer stops |
| `sudo` on macOS and Linux | Never | For `start`, `restart`, `enable`, and `disable` |
| On Linux | Needs a graphical desktop. A login over SSH does not count. | Works on every machine with systemd |

To skip the question, give the answer in the command:

```bash
leapmux daemon hub start --startup=boot
```

With login startup, LeapMux continues to run when you lock the screen or disconnect a remote desktop.

On Windows, login startup runs in your signed-in session and stops when you sign out of that session. It needs neither a password nor administrator approval. Boot startup requires your Windows account password and administrator approval. LeapMux gives the password to Windows and does not save it.

### Permissions for a service

On a Mac, choose one program to start solo mode at login. If macOS reopens LeapMux Desktop and also starts the service, only one can use the same data directory.

On macOS, `enable` and `start` for `worker`, `solo` and `dev` offer [Full Disk Access and optional Computer Use](/docs/getting-started/operating-system-permissions/#macos). Before login, macOS cannot show a prompt. Grant Full Disk Access to **LeapMux Service** before boot startup if your agents need protected files. A plain executable, such as a Worker that LeapMux copies over SSH, can lose access after an update that changes its path.

Press `Enter` while the command waits to skip a permission. The service still works with the access it has. With `--yes`, over SSH, or without a terminal, permission setup opens no window. Run `leapmux daemon worker status` to see missing permissions. Replace `worker` with your mode.

If you decline Computer Use, LeapMux does not ask again. To enable it, [use the local command](/docs/workspace/computer-setup/#turn-computer-use-on). On Windows, choose login startup for Computer Use. Boot startup cannot control your desktop. See [Windows permissions](/docs/getting-started/operating-system-permissions/#windows).

## Everyday commands

| Command | What it does |
| --- | --- |
| `leapmux daemon hub status` | Shows whether LeapMux runs, the address, and the reason of the last failure |
| `leapmux daemon hub logs -f` | Shows the log, and follows it |
| `leapmux daemon hub restart` | Stops LeapMux, and starts it again |
| `leapmux daemon hub stop` | Stops LeapMux until the next login or boot |
| `leapmux daemon hub start` | Starts it again now, with the same settings |
| `leapmux daemon hub enable` | Installs or repairs the service without starting it |
| `leapmux daemon hub disable` | Removes the service, and forgets its saved flags. Stop LeapMux first. |

For `solo`, `worker`, and `dev`, a stop or a restart ends every agent, shell, and command on that machine. The agents start again at the next start of LeapMux, but a turn that was cut off does not continue. A stop of a `hub` ends no agent, because the agents run on the Workers. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) has the details.

Use these commands instead of `systemctl`, `launchctl`, or the Windows service tools. They wait until LeapMux is ready or has saved its data. The [reference of `leapmux daemon`](/docs/reference/commands/daemon/) lists every flag.

With boot startup, an account that cannot use `sudo` can still run `status`, `logs`, and `stop`. In place of `start` and `restart`, restart the computer with another account, for example with `sudo reboot`.

## Check status and logs

```bash
leapmux daemon hub status
```

The first line shows the state, such as `Hub: Running` or `Hub: Failed`. `Full log:` shows the file of the current start. A script can use `status --json` and the [exit code](/docs/reference/cli-reference/): `0` when LeapMux runs, `8` when it is stopped, and `1` when it failed.

```bash
leapmux daemon hub logs -n 200
```

`logs` prints the last lines of the current start, 100 by default. When LeapMux does not run, it prints those of the last start. Older logs are in `~/.local/state/leapmux/<mode>/logs/`, one for each start. LeapMux keeps the current start and the ten before it. For each start, it keeps at most 12 MiB, so a Hub that runs for months loses its oldest lines.

## After a crash

LeapMux does not start a service again when it crashes, or when it fails at startup. The service stays stopped until the next login or boot, or until you start it. For example, a Hub stays down when its PostgreSQL server is not ready while the machine boots.

- For a Hub that other people use, let a monitor check [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints), and start the Hub yourself when the check fails.
- After a power failure or a crash, the database can count the old Hub as running for up to 30 seconds. A start in that time fails with `another Hub is already running`. This also happens when the machine boots again within 30 seconds. Wait, and run `leapmux daemon hub start`.

If you need an automatic restart, use [a container](/docs/self-hosting/containers/) with a restart policy, or your own supervisor. `leapmux daemon hub run` runs LeapMux in the foreground for this purpose, without a service.

## Change the settings of a service

Put your options into the [config file](/docs/self-hosting/configuration/), and restart:

```bash
leapmux daemon hub restart
```

A service also has settings of its own. LeapMux saves them at the first start:

| Saved setting | How to change it |
| --- | --- |
| The flags that you gave to `start` or `restart`, such as `--listen` | Give the flag again: `leapmux daemon hub restart --listen 127.0.0.1:4400`. The other flags stay. |
| Login or boot startup | `leapmux daemon hub restart --startup=boot` |
| The path of the `leapmux` program | Run `stop`, `enable`, and `start` with the other program. After an upgrade, a restart [is normally enough](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path). |
| The `PATH` of your shell | Run `stop`, `disable`, and `start`. This also forgets the flags. |

- A saved flag wins over the config file, also at the next boot. Prefer the config file, so that you find every option in one place.
- Each new value of `--listen` replaces the whole saved list.
- LeapMux shows every change of the service, and asks before it applies it.

## Give the service environment variables

A service sees no variable of your shell except `PATH`, and `XDG_STATE_HOME` and `XDG_DATA_HOME` if you set them. In the following two cases, you need no other variable:

- **API keys for agents:** A Worker starts agents through your login shell. An agent therefore sees the variables of your shell profile, such as `~/.zshrc` or `~/.bashrc`.
- **Options of LeapMux:** Use the config file, not `LEAPMUX_` variables.

For other variables, such as a network proxy, write a YAML file with one string for each name:

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

Give the absolute path of the file once. LeapMux saves the path:

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux reads the file at each start, so a later change needs only a restart. If the file contains a secret, allow only your account to read it.

- `--environment-file=` with no path removes the file from the service.
- If you add `PATH` to the file later, give the flag again. Otherwise the saved `PATH` still applies.
- The file cannot change the account. It must not contain `HOME`, `USER`, `LOGNAME`, `UID`, `EUID`, or `SUDO_USER`, or their Windows forms `USERNAME`, `USERPROFILE`, `HOMEDRIVE`, and `HOMEPATH`.

## Use the commands in a script

A script cannot answer the questions of `start`, so give the answers as flags:

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` confirms the installation of the service. It cannot supply a password for `sudo` or Windows boot startup. A person must type it, for example over `ssh -t`.
- `--timeout` changes how long a command waits. By default, it is 1 minute for `start`, 3 minutes for `stop`, 4 minutes for `restart`, and 3 seconds for `status`. After the time, LeapMux can still continue to start or stop. Run `status` before you try again.
- The operating system ends LeapMux by force when a shutdown takes more than 3 minutes.

## Move the data directory

You can move an instance to another path on the same machine, for example to a larger disk. For another machine, [restore a backup](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub) instead.

1. Stop and remove the service:

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. Move the directory. Your account must own the new parent directory. Do not copy the data: two copies of a Worker would use the same identity. For `solo` and `dev`, move the whole directory with `hub/` and `worker/`.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. Write the new path into the config file, here `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. Start the service. The command asks its questions again, because the saved settings belong to the old path:

   ```bash
   leapmux daemon hub start
   ```

The logs do not move. For a Worker, the saved keys of your other Workers do not move either, so it trusts the next key that each of them shows. To keep the old keys, note the directory above `logs/` in the line `Full log:` before and after the move. Stop the Worker, copy the file `cross-worker-pins.json` from the old directory to the new one, and start the Worker again.

## Run several instances

The data directory identifies an instance. To run two Hubs on one machine, give each one its own config file with its own `data_dir` and `listen`. Then pass the same `--config` to every command:

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## Names of the services

You need these names only to find a service in the tools of your operating system. `<id>` has 16 characters, and `start` prints the full name after `Definition:`.

| System | Login startup | Boot startup |
| --- | --- | --- |
| macOS (launchd) | `com.leapmux.<mode>.<id>` in `~/Library/LaunchAgents/` | The same name in `/Library/LaunchDaemons/` |
| Linux (systemd) | `leapmux-<mode>-<id>.service` in `~/.config/systemd/user/` | The same name in `/etc/systemd/system/` |
| Windows | The scheduled task `leapmux-<mode>-<id>` | The Windows service `leapmux-<mode>-<id>` |

## If something goes wrong

Run `leapmux daemon <mode> status` first. It shows the reason of the last failure. [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/) explains the messages.

## Related

- [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/): install a new version, save the data, or remove LeapMux.
- [Your Machines (Workers)](/docs/machines/workers/): stop or restart a Worker from the app.
