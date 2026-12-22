---
title: "Fix Service and Container Problems"
description: "Fix a LeapMux service or container that does not start, does not come back after a reboot, or cannot be reached. Find the message, then follow the steps."
type: docs
weight: 5
---

This page helps when LeapMux runs as a background service or in a container and does not start, does not stop, or cannot be reached. For the app on your computer, see [Fix LeapMux Desktop Problems](/docs/troubleshooting/desktop-app/).

## Read the reason first

Run this on the machine of the service, as the account that runs LeapMux. Replace `hub` with `solo`, `worker`, or `dev` for another [mode](/docs/self-hosting/run-modes/):

```bash
leapmux daemon hub status
```

After a failure, the first line is `Hub: Failed`, and `Reason:` shows the message. Look for this message below. If you started LeapMux with `--config` or `--data-dir`, add the same option here. Without it, the command looks at another instance.

For a container, read its log:

```bash
docker logs <container>
```

## A service does not start

### "Startup wait expired"

LeapMux did not become ready within one minute. It can still continue to start, for example while it updates a large database.

1. Run `leapmux daemon hub status` until it shows `ready` or a failure.
2. If the machine is always this slow, wait longer the next time: `leapmux daemon hub start --timeout 5m`.

### "login startup requires an active desktop session", or "Failed to connect to bus"

You chose login startup on a Linux machine, and your account has no graphical desktop session there. A login over SSH does not count. Use boot startup, which also runs while nobody is logged in:

```bash
leapmux daemon hub start --startup=boot
```

If the account has a desktop session, you see "Failed to connect to bus" in a shell from `sudo` or `su`. Log in to the account directly, for example with `ssh`, and run the command again.

### "noninteractive setup requires", or "interactive prompts are disabled"

The first start asks two questions. A script, a CI job, or a coding agent cannot answer them. Give the answers in the command:

```bash
leapmux daemon worker start --startup=boot --yes
```

On macOS and Linux, boot startup also needs `sudo`. A script can use it only when `sudo` asks for no password. Do not allow `sudo` without a password for the account of a Worker, because every agent could then become `root`. Run the command with `ssh -t`, and type the password.

### "address already in use"

Another program uses port 4327. Often, it is a LeapMux that already runs.

1. Find the program:
   - macOS and Linux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. If it is LeapMux in another mode, stop the one that you do not need, for example with `leapmux down`. Its service starts again at the next login or start of the computer. To prevent this, also run `leapmux daemon solo disable`.
3. If you need both programs, give LeapMux another port in its [config file](/docs/self-hosting/configuration/). Keep the address in front of the port. Without it, LeapMux listens on every network:

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. Start LeapMux again. If a reverse proxy points at the Hub, change the port there too.

In Docker, change only the port of the host: `-p 127.0.0.1:4400:4327`.

### "another Hub is already running"

The database allows one Hub at a time. After a crash or a power failure, it counts the old Hub as running for up to 30 seconds.

1. Wait 30 seconds, and start the Hub again.
2. If the message comes again, a second Hub uses the same database. Find it and stop it.

### "the data directory is in use by another instance"

LeapMux already runs with these files. On your own computer, LeapMux Desktop in solo mode and `leapmux up` use the same files. Quit the app before you run `leapmux up`. [Fix LeapMux Desktop Problems](/docs/troubleshooting/desktop-app/) describes the other direction.

### "the data directory … belongs to …"

Each data directory belongs to one mode and to one account of the operating system. The message has one of these causes:

- **You used another account,** for example `root` through `sudo`. Run the command as the account that created the directory.
- **You used another mode,** for example `hub` with the directory of `solo`. Give each mode its own directory with `--data-dir`.
- **You moved only a part of a directory.** For `solo` and `dev`, keep `hub/` and `worker/` together in their parent directory.

You can [move a complete directory](/docs/self-hosting/services/#move-the-data-directory) to another path. To use the data under another account, [restore a backup](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

### "The program of the service … does not exist any more", or "The service runs …, not …"

The service remembers the full path of its program, and you now run another one, usually after an upgrade.

- **The saved program does not exist any more:** Type `y`. The service then runs the program that you used for this command.
- **The saved program still exists:** The service continues to use it. To switch, stop the service, run the command that LeapMux prints, and start the service again.

See [When the program has a new path](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path).

### "boot startup needs sudo", or "is not in the sudoers file"

Boot startup needs `sudo` to install and to start the service, and your account cannot use it. `sudo` itself can also print "Sorry, user … may not run sudo".

- **An account without the right:** Let an administrator add it. On Debian and Ubuntu, `sudo usermod -aG sudo alice` adds the account `alice`. Log in again as `alice` afterwards.
- **The account of a Hub that lost this right on purpose,** as in [Host a Hub on Your Server](/docs/guides/host-a-hub/): Do not give the right back. Instead, use another account to [restart the computer](/docs/self-hosting/services/#everyday-commands).

Do not run `sudo leapmux`, because the service would then run as `root`.

### Windows refuses the password

Windows keeps the password that you gave to the service. After you change the password of your account, Windows cannot start LeapMux any more. Give the new password:

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` asks for the password. If Windows asks for permission to give your account a logon right, approve it.

### "The native definition is missing", or "differs from the saved configuration"

Another program, or a manual change, removed or changed the service in the operating system. Install it again with these commands:

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## LeapMux does not run after a reboot or a crash

1. Run `leapmux daemon hub status`, and read these lines:
   - `Startup: Login` means that LeapMux waits until you log in. Change it with `leapmux daemon hub restart --startup=boot`.
   - `Configured: false` means that no service is installed. Run `leapmux daemon hub start`.
   - `Hub: Failed` means that the start failed, or that LeapMux crashed. The reason is below.
2. Correct the reason, and run `leapmux daemon hub start`.

LeapMux [does not start again by itself](/docs/self-hosting/services/#after-a-crash) after a crash or a failed start.

## A command refuses because LeapMux runs

`start` works only when LeapMux is stopped. To restart a running instance, use `leapmux daemon hub restart`. `disable` and `leapmux daemon worker deregister` also need a stopped instance, so run `stop` first.

## "Shutdown could not be confirmed."

LeapMux did not stop within three minutes. The shutdown can still continue.

1. Run `leapmux daemon hub status`. When it shows `Stopped`, start LeapMux again.
2. If it still runs, read the end of the log with `leapmux daemon hub logs`, and run `stop` once more.

## Another computer cannot open LeapMux

The browser of the other computer shows "connection refused", or it waits without an answer.

1. Check that `leapmux daemon <mode> status` shows `Running`.
2. Check the address. `solo`, and each Hub with `listen: 127.0.0.1:4327`, answers only on the same machine:
   - For `solo`, [add a network address](/docs/machines/phone-and-other-devices/).
   - For a Hub behind a proxy, open the HTTPS address of the proxy instead.
3. Check that the firewall of the machine allows the port.

## A container stops immediately

### "LEAPMUX_MODE must be one of: hub, worker, dev, solo"

The container does not know what to run. Add `-e LEAPMUX_MODE=hub` or another mode. [Run in a Container](/docs/self-hosting/containers/) has the complete commands.

### "The Worker is unregistered"

The volume has no registration of this Worker. Either you did not register it, or the container uses another volume. [Register it](/docs/self-hosting/containers/#run-a-worker) with the same volume, and start the container again.

### "UID … cannot write …"

The container runs as another account than the owner of the directory in the message.

- **A directory of your host:** Start the container with `--user root`, `LEAPMUX_UID`, and `LEAPMUX_GID`, and give it the IDs of the owner. See [Choose the user of the container](/docs/self-hosting/containers/#choose-the-user-of-the-container).
- **A volume that another UID used before:** Use that UID again, or start with a new volume. A change of the owner with `chown` does not help, because LeapMux ties its data to the UID that created it.

An empty directory of your host has a third way: `sudo chown -R 1000:1000 <directory>`.

### "unable to setgid to root", "Operation not permitted", or "Read-only file system"

Your platform removed rights that the start of the container needs. [Restrict the container](/docs/self-hosting/containers/#restrict-the-container) lists the options for each case.

## A container runs, but it does not work

### The port does not answer

The mode `solo` listens only inside the container. Use `LEAPMUX_MODE=dev` for a Hub and a Worker in one container. If the mode is `hub` or `dev`, check with `docker ps` that the port is published, for example `127.0.0.1:4327->4327/tcp`. This example answers only on the same machine.

### The launcher shows "No agents available"

The official images hold no coding agent. [Build an image that adds one](/docs/self-hosting/containers/#add-a-coding-agent).

### The Hub uses SQLite instead of my database

A variable such as `LEAPMUX_HUB_STORAGE_TYPE` has no effect. Set the options of `storage` in the config file `/home/leapmux/.config/leapmux/hub/hub.yaml`:

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` cannot reach LeapMux

If the container switches the user with `LEAPMUX_UID`, `docker exec` runs as `root`, and LeapMux refuses it. Add the account:

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### The accounts and workspaces are gone in the new container

The new container uses another volume, or none. `docker inspect <container>` shows the volume below `Mounts`. Start the container again with the old volume at `/home/leapmux`.

## Related

- [Run as a Service](/docs/self-hosting/services/): startup, settings, and logs.
- [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/): a machine is offline, or a proxy causes problems.
- [Fix Sign-in and Data Problems](/docs/troubleshooting/auth-and-data/): the Hub does not start after a restore, or nobody can sign in.
