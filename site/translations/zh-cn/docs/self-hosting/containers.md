---
title: "在容器中运行"
description: "使用 Docker 或 Compose 运行 LeapMux Hub 或 Worker：先创建管理员，在镜像中添加编程智能体，保留数据，并设置用户。"
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

本页介绍如何在容器中运行 [Hub、Worker 或两者](/docs/self-hosting/run-modes/)。镜像是公开的，支持 x64 和 ARM64：`{{< container-image >}}`。

请先了解以下几点：

- **镜像不包含编程智能体。**\ 运行 Worker 的容器需要使用添加了智能体的[自定义镜像](#add-a-coding-agent)。
- **第一个打开新 Hub 的人会成为其管理员。**\ 因此，下面的步骤会在启动 Hub 之前创建管理员。
- **数据卷保存所有必须保留的内容：**\ 数据库、密钥以及智能体的登录信息。如果没有数据卷，新容器启动时将不包含任何数据。

## 运行 Hub {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. 创建管理员。替换其中的 `alice`。该命令会要求输入密码，并输出 `Created administrator "alice"`：

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. 使用同一个数据卷启动 Hub：

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. 创建文件 `compose.yaml`：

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

2. 创建管理员。替换其中的 `alice`。该命令会要求输入密码：

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. 启动 Hub：

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

然后在同一台机器上打开 `http://localhost:4327` 并登录。选项中的地址 `127.0.0.1` 使该端口不对其他机器开放。如需从其他机器访问 Hub，请在其前面部署提供 HTTPS 的[反向代理](/docs/self-hosting/reverse-proxy/)，并保留 `127.0.0.1`。此时，Hub 看到的代理地址是 [Docker 网络中的一个地址](/docs/self-hosting/reverse-proxy/#other-setups)，您必须信任该地址。

选项 `--stop-timeout 180` 为 LeapMux 留出 3 分钟来保存数据。默认情况下，Docker 会在 10 秒后强制终止容器。

## 添加编程智能体 {#add-a-coding-agent}

Worker 启动的是在其所在容器中找到的智能体。因此，使用官方镜像时，launcher 会显示“No agents available”（没有可用的智能体）。请构建包含您所用智能体的镜像。以下 `Dockerfile` 添加了 Codex：

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- 以同样的方式添加项目所需的编译器和工具。
- 将程序安装到系统目录中，就像这里的 `npm install -g` 那样。数据卷挂载在主目录上，因此新镜像无法更新主目录中的程序。
- 保留最后一行。这样，LeapMux 和您的智能体就不会以 `root` 身份运行。
- 不支持 Alpine Linux 的智能体需要使用 `{{< container-image ubuntu >}}` 和 `apt-get`。

## 同时运行 Hub 和 Worker {#run-a-hub-and-a-worker-together}

`dev` 模式在一个容器中同时运行两者，并支持账户和登录。请使用上一节中的镜像 `my-leapmux`。

1. 创建管理员。在此模式下，Hub 将数据保存在 `dev/hub` 中：

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. 启动容器：

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. 打开 `http://localhost:4327` 并登录。打开一个终端标签页，在其中登录您的智能体，例如使用 `codex login --device-auth`。数据卷会保留此登录信息。

在 `dev` 模式下，任何能够打开该地址的人都可以创建账户。如需防止这种情况，请在 **Preferences → Administration → Sign-Up & Access** 中关闭 **Open sign-up**。

不要在容器中使用 `solo` 模式。该模式监听容器内部的 `127.0.0.1`，因此已发布的端口不会响应。

## 运行 Worker {#run-a-worker}

Worker 会主动连接到您的 Hub，因此其容器不发布任何端口。

1. 在 LeapMux 中，点击 **Workers** 分区中的 **+**。保持对话框打开，因为注册密钥就在其中。
2. 在临时容器中注册 Worker。从对话框中复制地址和密钥：

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. 使用同一个数据卷启动 Worker：

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

该 Worker 会显示在 **Workers** 分区中，并带有绿色圆点。

## 选择镜像 {#choose-an-image}

| 镜像 | 内容 |
| --- | --- |
| `{{< container-image >}}` | 包含 Git、Bash 和 Zsh 的 Alpine Linux |
| `{{< container-image ubuntu >}}` | 包含相同工具的 Ubuntu |
| `{{< container-image browser >}}` | 包含浏览器的 Alpine Linux，大约多占用 1 GB |
| `{{< container-image ubuntu-browser >}}` | 包含浏览器的 Ubuntu，大约多占用 1 GB |

- **如需使用浏览器标签页，**\ 请为 Worker 使用包含浏览器的镜像。该镜像运行浏览器时不使用沙盒，因为普通容器无法使用沙盒。因此，有害页面能够以容器中 `leapmux` 账户的身份执行操作。请参阅 [Worker 上的浏览器支持](/docs/self-hosting/worker-browser/)。
- **`dev`** 是开发分支的最新构建，经常变化。
- **稳定版**还带有 `latest`、`<version>` 和 `<major>` 标签。如需使用表中的其他镜像，请在标签后加上相应的后缀，例如 `latest-ubuntu`。在生产环境中，请使用 `<version>` 标签，这样只有在您主动选择时才会升级。在首个稳定版发布之前，只有 `dev`。

## 配置容器 {#configure-the-container}

变量 `LEAPMUX_MODE` 是必需的，其值为 `hub`、`worker` 或 `dev`。所有其他选项和文件都与在主机上运行时相同。可以通过以下方式之一设置选项：

- **作为变量：**\ 例如 `-e LEAPMUX_HUB_LOG_LEVEL=debug`。`hub` 和 `dev` 的前缀为 `LEAPMUX_HUB_`，`worker` 的前缀为 `LEAPMUX_WORKER_`。变量不能设置 `storage` 选项。
- **在配置文件中：**\ 例如数据卷中的 `/home/leapmux/.config/leapmux/hub/hub.yaml`。请使用该文件设置外部数据库的地址。

如需使用主机上的配置文件，请将以下选项添加到 `docker run`：

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
使用外部数据库时，请为 `create-admin` 添加 `--config /home/leapmux/.config/leapmux/hub/hub.yaml`，并为运行该命令的容器提供相同的配置文件。如果没有该文件，此命令会在 SQLite 文件中创建账户。这样，Hub 就没有管理员，第一个打开它的人会成为管理员。
{{< /callout >}}

使用外部数据库时也要保留数据卷，因为其中包含文件 `encryption.key`。如果您希望使用多个数据卷，请在以下每个路径各挂载一个：

| 路径 | 保存的内容 |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | 数据库、加密密钥和 Worker 的身份 |
| `/home/leapmux/.local/state/leapmux` | 日志、未完成的注册和其他 Worker 的密钥 |
| `/home/leapmux/.config/leapmux` | 配置文件 |
| `/home/leapmux/.cache/leapmux` | LeapMux 可以重新下载的内容 |

智能体的登录信息不在这些路径中，例如可能位于 `/home/leapmux/.codex`。对于 Worker，在 `/home/leapmux` 挂载单个数据卷更简单。

## 使用运行中的容器 {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

请使用 Docker 停止、启动和重启 LeapMux。`leapmux daemon <mode> start`、`restart` 和 `enable` 命令会安装操作系统的服务，而容器中没有这种服务。

可以在应用中使用 **Restart Worker…** 重启 Worker。此操作不会安装新镜像。[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)介绍如何升级和备份容器。

Kubernetes 等程序可以检查端口 4327 上的 `/livez` 和 `/readyz`。请参阅[健康检查端点](/docs/self-hosting/configuration-reference/#health-endpoints)。设置 `terminationGracePeriodSeconds: 180`，同样留出 3 分钟。

## 选择容器的用户 {#choose-the-user-of-the-container}

LeapMux 以 `leapmux` 账户运行，其 UID 为 1000，GID 为 1000。使用命名卷时，无需执行任何操作。

如果挂载主机的目录（例如源代码目录），就需要考虑这一点。此时，智能体需要写入属于您的文件。有两种选择：

- **您的目录属于 UID 1000：**\ 直接挂载该目录。在大多数 Linux 机器上，第一个账户的 UID 就是 1000。`id -u` 会输出您的 UID。
- **您的目录属于其他 UID：**\ 以 `root` 身份启动容器，并向 LeapMux 提供您的 ID。LeapMux 会在启动前切换到这些 ID：

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

如果采用第二种选择，请遵守以下规则：

- **对使用该数据卷的每个容器使用相同的选项，**\ 包括运行 `create-admin` 和 `register` 的容器。
- **从新的数据卷开始。**\ LeapMux 将其数据与创建数据的 UID 绑定，并拒绝在其他 UID 下使用这些数据。
- **为 `docker exec` 添加 `--user leapmux`，**\ 因为在此容器中，`docker exec` 以 `root` 身份运行。
- **不要使用只读的根文件系统。**\ LeapMux 会将新的 ID 写入 `/etc/passwd` 和 `/etc/group`。
- **选择镜像未使用的 UID。**\ 例如，65534 属于 `nobody`。

不要只指定 `--user 1001:1001` 或其他 UID，而不进行其他设置。镜像中没有对应的账户，因此 LeapMux 找不到主目录，容器会停止。

{{< callout type="warning" >}}
如果使用 `--user root` 但未设置 `LEAPMUX_UID` 和 `LEAPMUX_GID`，LeapMux 和所有智能体都会在容器中以 `root` 身份运行。它们可以更改已挂载目录中的所有文件。如果智能体确实需要这样做，请将数据卷挂载到 `/root`，因为此时 LeapMux 会将其文件保存在那里。
{{< /callout >}}

## 限制容器 {#restrict-the-container}

某些平台会移除容器的部分权限。此时，LeapMux 需要更多选项。如果多行都适用，请将它们组合使用：

| 您使用的选项 | 还需设置 |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`。在 Kubernetes 中，对应的设置是 `allowPrivilegeEscalation: false`。 |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` 和 `--tmpfs /tmp` |
| `--cap-drop ALL`，以及 `LEAPMUX_UID` 或 `LEAPMUX_GID` | 使用 `--cap-add` 添加 `CHOWN`、`SETUID` 和 `SETGID`。Ubuntu 镜像还需要 `DAC_READ_SEARCH`。 |
| `--cap-drop ALL`，并且 LeapMux 以 `root` 身份运行 | `--cap-add CHOWN` |

镜像以数字形式指定用户，因此 Kubernetes 接受 `runAsNonRoot: true`，而无需 `runAsUser`。

如果您的自定义镜像通过脚本启动 LeapMux，不要在脚本中使用 `#!/command/with-contenv`。这一行会将 `HOME` 重新设为 `/root`，导致 LeapMux 无法写入其文件。

## 如果出现问题 {#if-something-goes-wrong}

请先运行 `docker logs <container>`。各种消息的说明，请参阅[解决服务与容器问题](/docs/troubleshooting/services-and-containers/)。

## 相关页面 {#related}

- [生产环境检查清单](/docs/self-hosting/production-checklist/)：供团队使用的 Hub 需要满足的条件。
- [管理 Worker](/docs/self-hosting/managing-workers/)：通过脚本注册，以及 Worker 的文件。
- [配置](/docs/self-hosting/configuration/)：选项、地址和数据库。
