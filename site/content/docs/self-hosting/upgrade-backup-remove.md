---
title: "Upgrade, Back Up, and Remove"
description: "Back up and restore a LeapMux Hub and its Workers, install a new version in the right order, go back to the old version, and remove an instance completely."
type: docs
weight: 12
---

This page shows how to save the data of a Hub, how to install a new version, and how to remove LeapMux from a server. For LeapMux on your own computer, see [Update](/docs/getting-started/installation/#update) and [Remove](/docs/getting-started/installation/#remove) on the installation page.

The examples use a Hub that runs as [a service](/docs/self-hosting/services/) with the default directories and SQLite. Log in as the account that runs the Hub, not as `root`. For Docker, see [the container section](#containers).

If this account cannot use `sudo`, as after [Host a Hub on Your Server](/docs/guides/host-a-hub/), run each `sudo` command of this page with another account. With that account, also run `sudo reboot` in place of `leapmux daemon hub start` and `leapmux daemon hub restart`. The Hub then [starts with the server](/docs/self-hosting/services/#everyday-commands).

## Back up a Hub

A backup of a Hub has two parts, and one is useless without the other:

- **The database** holds the accounts, the workspaces, and the settings.
- **`encryption.key`** is the key that decrypts the database. The Hub does not start without it.

You can make the backup while the Hub runs. The command-line program of SQLite writes a complete copy of a database in use. Install it first, for example with `sudo apt install sqlite3`.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

Encrypt the directory, and keep it on another machine. Whoever has both files can read everything that the Hub encrypts.

{{< callout type="warning" >}}
Do not copy `hub.db` with `cp` while the Hub runs. [SQLite can still have changes in other files](https://www.sqlite.org/howtocorrupt.html), and the copy can be broken. Use the command above, or stop the Hub first.
{{< /callout >}}

- **PostgreSQL or MySQL:** Use the tool of the database, such as `pg_dump` or `mysqldump`, and copy `encryption.key` at the same time.
- **Another data directory or `encryption_key_path`:** Use the paths of your config file. `leapmux recover db path --config <file>` prints the path of the SQLite database.
- **The config file:** Copy `~/.config/leapmux/hub/hub.yaml` too, if you have one.
- **`leapmux up` and the mode `dev`:** The files are in `~/.local/share/leapmux/solo/hub/` and `~/.local/share/leapmux/dev/hub/`.

## Back up a Worker

The Hub does not have the conversations of your agents. They are on each Worker, in `~/.local/share/leapmux/worker/`:

| File | Without a backup |
| --- | --- |
| `credentials.json` | You must [register the machine again](/docs/machines/outbound-worker/), and it becomes a new Worker |
| `worker.db` | The conversations, the terminal output, and the saved SSH hosts are lost. When the account has no other machine, its workspace titles and its shared memory are lost too. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

Protect both files. `credentials.json` can act as this Worker, and `worker.db` is not encrypted. Your repositories and the sign-ins of your agents are not in this backup.

On macOS, you can omit `LeapMux Computer Use.app` from a Worker backup. The Worker copies it from LeapMux Desktop when it starts the companion. Deleting the data directory removes the copy and leaves the [macOS permissions](/docs/workspace/computer-setup/#permissions-for-macos) in place.

Some Workers keep these files in another directory:

- **`leapmux up` and the mode `dev`:** `~/.local/share/leapmux/solo/worker/` and `~/.local/share/leapmux/dev/worker/`
- **A machine that LeapMux connects to over SSH:** `~/.local/share/leapmux/ssh-worker/hubs/<id>/` on that machine

## Restore a Hub

You can restore on the same server or on a new one. On a new server, first [install LeapMux and write the config file](/docs/guides/host-a-hub/). Do not create an administrator, and do not start the Hub.

1. On the same server, stop the Hub, and move the old files away. This also removes `hub.db-wal` and `hub.db-shm`, which belong to the old database:

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. Copy the two files of one backup into the data directory:

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Start the Hub:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. Sign in. When the Hub has the same address as before, its Workers connect again by themselves, within a few minutes.

The backup of a Hub does not hold the workspace titles and the [shared memory](/docs/workspace/shared-memory/). The Workers have them. After the restore, they bring each other up to date through the Hub, and you do not have to do anything. When two machines changed the same entry before that, the later change counts. A workspace that somebody created after the backup is gone. Its entries stay in the shared memory, where you can move or delete them.

Copy only these files, not a whole data directory of another account. The directory `lifecycle/` belongs to the account that created it, and another account cannot use it.

- **PostgreSQL or MySQL:** Load your dump with the tool of the database, and restore `encryption.key`.
- **A Worker that you registered after the backup:** The restored Hub does not know it, and refuses it with `HTTP 401`. [Remove its old registration, and register it again](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running`:** The backup is less than 30 seconds old. Wait, and start the Hub again.

To restore a Worker, stop it, move the old `worker.db*` files away, copy `credentials.json` and `worker.db` into its data directory, and start it. Never run the same `credentials.json` on two machines. Another machine of the same account brings the titles and the shared memory up to date, so keep one online. Without another machine, the state of the backup counts.

## Upgrade

{{< callout type="warning" >}}
Back up the Hub and the Workers first, and keep the old program. While LeapMux is in pre-release, a new version can change the structure of the database without a conversion of the existing data. The old program and the backup are then the only way back.
{{< /callout >}}

LeapMux does not promise that different versions work together. Upgrade the Hub first, and then all its Workers without a long pause. A restart of the Hub does not stop your agents. A restart of a Worker stops the agents and shells on that machine. The agents start again afterwards, but a turn that the restart cut off does not continue.

Do these steps on the server of the Hub, and then on each Worker with `worker` instead of `hub`:

1. Make the backup, as shown above.
2. Keep a copy of the old program:

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. Install the new version in the same way as before. With the install script and the directory `/usr/local/bin`:

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. Restart the service. LeapMux updates its database during the start:

   ```bash
   leapmux daemon hub restart
   ```

   If the account cannot use `sudo`, run `sudo reboot` with another account instead.

5. For the Hub, check the versions. `cli` is the program on this machine, and `hub` is the running Hub:

   ```bash
   leapmux version --hub https://hub.example.com
   ```

Then reload the open browser windows. In the **Workers** section, a mark shows each machine whose version differs from the Hub.

### When the program has a new path

The service remembers the full path of the program. With the install script and with Homebrew, this path stays the same, and a restart is enough. The path changes when you extract the new version into another directory.

`start`, `restart`, and `leapmux up` compare the saved program with the one that you run:

- **The saved program does not exist any more:** LeapMux says so, shows the changed service, and asks. Type `y`. The service then runs the program that you used for this command. A start at login or at boot cannot make this change, so run `restart` directly after the upgrade.
- **The saved program still exists:** The service keeps it, so that a test version never takes over your service. LeapMux prints both paths, and the command that switches.

To switch, stop the service, and run `enable` and `start` with the new program. For example, with the new version in `/opt/leapmux-new`:

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### Other machines

- **Machines over SSH:** Open the menu of the machine in the **Workers** section. See [Your Machines (Workers)](/docs/machines/workers/).
- **LeapMux Desktop:** Install the new version of the app. See [Install LeapMux](/docs/getting-started/installation/).

## Go back to the old version

When the new version does not work, put the old program and the backup back:

1. Stop the service with `leapmux daemon hub stop`.
2. Put the old program back:

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   With another account than the one of the Hub, write the full path of the copy, for example `/home/leapmux/leapmux-old`.

3. [Restore the backup](#restore-a-hub), because the old program can fail with a database that a newer version already changed. You lose every change since the backup.

Do not expect to download the old version again: only the three newest pre-releases stay available.

## Containers

You need a new container for a new version. A restart, also from the app, keeps the old image. The names are those of [Run in a Container](/docs/self-hosting/containers/).

Back up the Hub. Docker can copy files out of a stopped container. For a Worker, write `worker` instead of `hub` in the path and in the name:

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

Upgrade with the same volume:

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

The first command keeps the old image under the name `leapmux-old`, so that you can go back to it.

Then run the `docker run` command of the Hub again, with the same options. With Compose, run `docker compose pull` and `docker compose up -d` instead. For [an image of your own](/docs/self-hosting/containers/#add-a-coding-agent), run `docker build --pull -t my-leapmux .` in place of `docker pull`.

To restore, copy the two files into a new volume, here `leapmux-restored`. Then start the Hub with this volume:

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## Remove LeapMux from a server

{{< callout type="warning" >}}
Step 4 deletes the accounts, the workspaces, the keys, and the conversations of this instance. You cannot undo it without a backup.
{{< /callout >}}

1. Note the path after `Full log:`. You need it in step 4:

   ```bash
   leapmux daemon hub status
   ```

2. Stop LeapMux:

   ```bash
   leapmux daemon hub stop
   ```

   For a Worker, use `worker` instead of `hub` in each command. After the stop, also remove it from its Hub with `leapmux daemon worker deregister`.

3. Remove the service:

   ```bash
   leapmux daemon hub disable
   ```

   A service that starts with the computer needs `sudo` for this step. If the account does not have this right, run `sudo usermod -aG sudo leapmux` with another account first. Then log in again as the account of the Hub, because a login keeps its old rights.

4. Delete the data directory and the state directory. By default, these are `~/.local/share/leapmux/<mode>` and `~/.local/state/leapmux/<mode>`. If you chose another data directory, the state directory is the one above `logs/` in the path from step 1.
5. When no other instance uses them, delete the config files in `~/.config/leapmux`, the downloads in `~/.cache/leapmux`, and the program: `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

For a container, run `docker rm -f leapmux-hub`, and then `docker volume rm leapmux-hub` to delete the data.

## Related

- [Encryption and Data](/docs/security/encryption-and-data/): what is in each file, and how to change the key.
- [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/): LeapMux does not start after an upgrade.
- [Recover Access](/docs/self-hosting/recover/): nobody can sign in.
