---
title: "Run in a Container"
description: "Run a LeapMux Hub or Worker with Docker or Compose: create the administrator first, add a coding agent to the image, keep the data, and set the user."
type: docs
weight: 4
---

This page shows how to run a [Hub, a Worker, or both](/docs/self-hosting/run-modes/) in a container. The images are public, for x64 and ARM64: `{{< container-image >}}`.

Read these facts first:

- **The images hold no coding agent.** A container with a Worker needs [an image of your own](#add-a-coding-agent) that adds one.
- **The first person who opens a new Hub becomes its administrator.** So the steps below create the administrator before they start the Hub.
- **The volume holds everything that must survive:** the database, the keys, and the sign-ins of your agents. Without it, a new container starts empty.

## Run a Hub

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. Create the administrator. Replace `alice`. The command asks for a password and prints `Created administrator "alice"`:

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. Start the Hub with the same volume:

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. Create the file `compose.yaml`:

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. Create the administrator. Replace `alice`. The command asks for a password:

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Start the Hub:

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

Then open `http://localhost:4327` on the same machine, and sign in. The address `127.0.0.1` in the options keeps the port closed for other machines. To reach the Hub from there, put [a reverse proxy](/docs/self-hosting/reverse-proxy/) with HTTPS in front of it, and keep `127.0.0.1`. The Hub then sees the proxy at [an address of the Docker network](/docs/self-hosting/reverse-proxy/#other-setups), and you must trust that address.

The option `--stop-timeout 180` gives LeapMux three minutes to save its data. By default, Docker ends a container by force after 10 seconds.

## Add a coding agent

A Worker starts the agents that it finds in its own container. In the official images, the launcher therefore shows "No agents available". Build an image that adds your agent. This `Dockerfile` adds Codex:

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- Add the compilers and tools of your projects in the same way.
- Install programs into system directories, as `npm install -g` does here. The volume covers the home directory, so a new image cannot update a program there.
- Keep the last line. LeapMux and your agents then do not run as `root`.
- An agent that does not support Alpine Linux needs `{{< container-image ubuntu >}}` and `apt-get`.

## Run a Hub and a Worker together

The mode `dev` runs both in one container, with accounts and sign-in. Use the image `my-leapmux` from the last section.

1. Create the administrator. In this mode, the Hub keeps its data in `dev/hub`:

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. Start the container:

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. Open `http://localhost:4327`, and sign in. Open a terminal tab, and sign in to your agent there, for example with `codex login --device-auth`. The volume keeps this sign-in.

In `dev`, everybody who can open the address can create an account. To prevent this, turn off **Open sign-up** in **Preferences → Administration → Sign-Up & Access**.

Do not use the mode `solo` in a container. It listens on `127.0.0.1` inside the container, so the published port does not answer.

## Run a Worker

A Worker connects to your Hub, so its container publishes no port.

1. In LeapMux, click **+** in the **Workers** section. Keep the dialog open, because it holds the registration key.
2. Register the Worker in a temporary container. Copy the address and the key from the dialog:

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. Start the Worker with the same volume:

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

The Worker appears in the **Workers** section with a green dot.

## Choose an image

| Image | Contents |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux with Git, Bash, and Zsh |
| `{{< container-image ubuntu >}}` | Ubuntu with the same tools |
| `{{< container-image browser >}}` | Alpine Linux with a browser, about 1 GB larger |
| `{{< container-image ubuntu-browser >}}` | Ubuntu with a browser, about 1 GB larger |

- **For browser tabs,** use an image with a browser on the Worker. It runs the browser without its sandbox, because a normal container cannot use it. A harmful page can then act as the account `leapmux` in the container. See [Browser Support on a Worker](/docs/self-hosting/worker-browser/).
- **`dev`** is the newest build of the development branch. It changes often.
- **Stable releases** also get the tags `latest`, `<version>`, and `<major>`. For another image of the table, add its suffix, such as `latest-ubuntu`. In production, use the tag `<version>`, so that an upgrade happens only when you choose it. Before the first stable release, only `dev` exists.

## Configure the container

The variable `LEAPMUX_MODE` is required. It is `hub`, `worker`, or `dev`. All other options and files are the same as on a host. Set an option in one of these ways:

- **As a variable:** For example `-e LEAPMUX_HUB_LOG_LEVEL=debug`. The prefix is `LEAPMUX_HUB_` for `hub` and `dev`, and `LEAPMUX_WORKER_` for `worker`. A variable cannot set a `storage` option.
- **In the config file:** For example `/home/leapmux/.config/leapmux/hub/hub.yaml` in the volume. Use the file for the address of an external database.

To use a config file of the host, add this option to `docker run`:

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
With an external database, add `--config /home/leapmux/.config/leapmux/hub/hub.yaml` to `create-admin`, and give that container the same config file. Without the file, the command creates the account in a SQLite file. The Hub then has no administrator, and the first person who opens it becomes one.
{{< /callout >}}

Keep the volume also with an external database, because it holds the file `encryption.key`. If you prefer several volumes, mount one at each of these paths:

| Path | Holds |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | Databases, encryption keys, and the identity of a Worker |
| `/home/leapmux/.local/state/leapmux` | Logs, unfinished registrations, and the keys of other Workers |
| `/home/leapmux/.config/leapmux` | Config files |
| `/home/leapmux/.cache/leapmux` | Downloads that LeapMux can repeat |

The sign-in of an agent is outside these paths, for example in `/home/leapmux/.codex`. For a Worker, one volume at `/home/leapmux` is simpler.

## Work with a running container

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

Stop, start, and restart LeapMux with Docker. The commands `leapmux daemon <mode> start`, `restart`, and `enable` install a service of the operating system, and a container has none.

You can restart a Worker in the app with **Restart Worker…**. This does not install a new image. [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) shows an upgrade and a backup of a container.

A program such as Kubernetes can check `/livez` and `/readyz` on port 4327. See [Health endpoints](/docs/self-hosting/configuration-reference/#health-endpoints). Set `terminationGracePeriodSeconds: 180` for the same three minutes.

## Choose the user of the container

LeapMux runs as the account `leapmux` with the UID 1000 and the GID 1000. With named volumes, you have nothing to do.

This matters when you mount a directory of the host, such as your source code. The agents then need to write files that belong to you. You have two choices:

- **Your directory belongs to UID 1000:** Mount it. This is the first account on most Linux machines. `id -u` prints your UID.
- **Your directory belongs to another UID:** Start the container as `root`, and give LeapMux your IDs. LeapMux changes to these IDs before it starts:

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

With the second choice, keep these rules:

- **Use the same options for every container of the volume,** also for `create-admin` and `register`.
- **Start with a new volume.** LeapMux ties its data to the UID that created it, and it refuses the data under another UID.
- **Add `--user leapmux` to `docker exec`,** because `docker exec` runs as `root` in this container.
- **Do not use a read-only root file system.** LeapMux writes the new IDs to `/etc/passwd` and `/etc/group`.
- **Choose a UID that the image does not use.** For example, 65534 belongs to `nobody`.

Do not use `--user 1001:1001` or another UID alone. The image has no account for it, so LeapMux finds no home directory, and the container stops.

{{< callout type="warning" >}}
With `--user root` and without `LEAPMUX_UID` and `LEAPMUX_GID`, LeapMux and every agent run as `root` in the container. They can change every file of a mounted directory. If an agent really needs this, mount the volume at `/root`, because LeapMux then keeps its files there.
{{< /callout >}}

## Restrict the container

Some platforms remove rights from a container. LeapMux then needs more options. For several rows, combine them:

| You use | Also set |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. In Kubernetes, this is `allowPrivilegeEscalation: false`. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` and `--tmpfs /tmp` |
| `--cap-drop ALL`, and `LEAPMUX_UID` or `LEAPMUX_GID` | `--cap-add` for `CHOWN`, `SETUID`, and `SETGID`. The Ubuntu images also need `DAC_READ_SEARCH`. |
| `--cap-drop ALL`, and LeapMux runs as `root` | `--cap-add CHOWN` |

The images give their user as a number, so Kubernetes accepts `runAsNonRoot: true` without `runAsUser`.

If your own image starts LeapMux through a script, do not use `#!/command/with-contenv` in it. This line sets `HOME` back to `/root`, and LeapMux then cannot write its files.

## If something goes wrong

Run `docker logs <container>` first. [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/) explains the messages.

## Related

- [Production Checklist](/docs/self-hosting/production-checklist/): what a Hub for a team needs.
- [Manage Workers](/docs/self-hosting/managing-workers/): registration from a script, and the files of a Worker.
- [Configuration](/docs/self-hosting/configuration/): options, addresses, and databases.
