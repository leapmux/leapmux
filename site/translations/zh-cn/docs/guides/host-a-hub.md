---
title: "在自己的服务器上托管 Hub"
description: "将一台全新的 Linux 服务器设置为使用 HTTPS 的 LeapMux Hub，安全地创建管理员账户，并连接两台运行编程智能体的机器。"
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

本指南介绍如何将一台全新的 Linux 服务器设置为使用 HTTPS 的 Hub，然后将两台机器连接到该 Hub。Hub 是负责处理登录和转发消息的服务器。Worker 是在这些机器上运行智能体的程序。

如果有多人使用 LeapMux，或者您希望从任何设备访问自己的机器，就需要 Hub。如果只使用一台电脑，或者机器可以通过 SSH 访问，则[不需要 Hub](/docs/getting-started/choose-a-setup/)。

## 开始之前 {#before-you-begin}

- **一台服务器：**\ 运行 Debian 12、Ubuntu 24.04 或更高版本。更早的版本没有本指南所用 Web 服务器的软件包。该服务器具有公网 IP 地址，以及一个可以使用 `sudo` 的账户。
- **Hub 的域名：**\ 例如 `hub.example.com`。其 DNS 记录指向该服务器。请在每个步骤中使用您自己的域名。
- **端口 80 和 443：**\ 在防火墙中开放这两个端口，并保持端口 4327 关闭。
- **一台或两台用于运行智能体的机器：**\ 运行 Linux 或 macOS。机器上已安装您的编程智能体，并且您已登录该智能体。

## 设置服务器 {#set-up-the-server}

{{% steps %}}

### 为 Hub 创建账户 {#create-an-account-for-the-hub}

Hub 使用自己的账户运行，而不是以 `root` 身份运行。

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

第一条命令会要求设置新密码。请记住该密码，因为 `sudo` 稍后会要求输入它。对于其他问题，按 `Enter`。最后一条命令会切换到 `leapmux` 账户。请一直使用此 shell，直到后面的步骤要求您退出。

### 安装 LeapMux 和 Caddy {#install-leapmux-and-caddy}

Caddy 是一个 Web 服务器。后面的步骤会用它启用 HTTPS。

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` 将程序放入 `/usr/local/bin`，所有账户都可以立即找到它。如果不设置，脚本会使用 `~/.local/bin`，而新账户要到下次登录后才能找到该位置的程序。

即使脚本提示您运行，也请勿运行 `leapmux up`。该命令启动的 LeapMux 仅供一台电脑使用，并且会占用 Hub 的端口。

### 暂时不对外开放 Hub {#keep-the-hub-private-for-now}

使用以下文件后，只有服务器上的程序可以访问 Hub。没有该文件时，Hub 会监听所有网络接口。

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### 创建管理员 {#create-the-administrator}

{{< callout type="warning" >}}
第一个打开新 Hub 的人会成为其管理员。请先创建您的账户，再让 Hub 可以从外部访问。
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

将 `alice` 替换为您自己的用户名，并输入至少 8 个字符的密码。该命令会输出 `Created administrator "alice"` 以及数据库的路径。该命令不需要 `--config`，因为您的配置文件只更改监听地址，而该命令不使用此地址。

### 启动 Hub {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux 会显示它将要安装的服务。输入 `y`。如果 `sudo` 随后要求输入密码，请输入账户 `leapmux` 的密码。该命令会输出 `Hub started.`。从现在起，Hub 也会随服务器一起启动。

### 启用 HTTPS {#add-https}

在文件的第一行中写入您的 Hub 的域名。

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy 会自动获取证书。稍等片刻，然后打开 `https://hub.example.com`。您会看到登录页面。

### 移除 Hub 账户的 `sudo` 权限 {#remove-the-sudo-right-of-the-hub-account}

现在可以从互联网访问 Hub，而 Hub 的账户不再需要 `sudo`。使用 `exit` 退出 `leapmux` 的 shell。然后使用您最初使用的账户运行以下命令：

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

重启会结束所有仍具有旧权限的程序。等待 1 分钟，然后再次打开 `https://hub.example.com`。能够看到该页面，就说明 Hub 已自动启动。

Hub 账户不能再重启该服务。当其他页面要求您运行 `leapmux daemon hub restart` 时，请改为使用最初的账户运行 `sudo reboot`。

### 在 Hub 中设置其地址 {#tell-the-hub-its-address}

以管理员身份登录。点击左上角的 **Menu** 按钮，然后选择 **Preferences…**。然后按以下顺序更改 **Administration** 下方的三项设置：

1. 在 **General** 中，将 **Public base URL** 设置为 `https://hub.example.com`。
2. 在 **General** 中，开启 **Secure cookies**。LeapMux 会让您退出登录。重新登录，然后再次打开 **Preferences…**。
3. 在 **Network Access** 中，找到 **Trusted reverse proxies**。点击 **Add → IP Address or Range**，然后输入 `127.0.0.1`。以同样的方式添加 `::1`，然后点击 **Apply**。

如果看不到这些页面，点击 **Unlock Administration…**，然后输入密码。

{{% /steps %}}

## 连接您的机器 {#connect-your-machines}

在每台机器上执行以下步骤。

{{% steps %}}

### 检查账户 {#check-the-account}

使用存放代码并已登录智能体的账户登录该机器。智能体可以执行该账户能够执行的所有操作，因此切勿使用 `root`。安装和启动需要 `sudo`，但 `sudo` 必须要求输入密码。运行以下命令进行检查：

```bash
sudo -k
sudo -n true
```

第一条命令让 `sudo` 忘记您之前输入的密码。第二条命令尝试免密码使用 `sudo`。出现错误消息才是正确的结果。

如果没有看到消息，说明 `sudo` 不需要密码，该机器上的所有智能体都可以成为 `root`。云服务器的第一个账户（例如 `ubuntu`）通常就是这种情况。请勿使用此账户。在 Debian 和 Ubuntu 上，请使用 `sudo adduser <name>` 和 `sudo usermod -aG sudo <name>` 创建另一个账户，并使用 `sudo -iu <name>` 切换到该账户。如果该账户中没有安装您的智能体，请在该账户中安装。然后登录智能体，并克隆您的仓库。

### 在机器上安装 LeapMux {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

此命令与在服务器上使用的命令相同。如果该账户已经在使用 `~/.local/bin`，也可以使用简短形式 `curl -fsSL https://leapmux.dev/install.sh | sh`。

在这里同样请勿运行 `leapmux up`。

### 注册机器 {#register-the-machine}

在 LeapMux 中，点击左侧边栏 **Workers** 分区中的 **+**。输入 **Worker name**，例如 `build-1`。从对话框中复制第一条命令，然后在该机器上运行。该命令类似于：

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

该命令会输出 `Worker registered.`。如果出现错误，请参阅[注册失败时](/docs/machines/outbound-worker/#when-registration-fails)。

### 启动 Worker {#start-the-worker}

在该机器上运行对话框中的第二条命令：

```bash
leapmux daemon worker start
```

该命令会询问 LeapMux 何时启动。输入 `2`，这样 Worker 在无人登录时也会运行。然后输入 `y`；如果 `sudo` 要求输入密码，再输入您的密码。对话框现在会显示该机器已在线。关闭对话框，并为下一台机器重新打开它，因为每个密钥只能使用一次。

{{% /steps %}}

## 确认结果 {#check-the-result}

在您自己的电脑上，[安装 `leapmux` 命令](/docs/getting-started/installation/)，然后运行：

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

第一条命令会打开浏览器以确认登录。第二条命令会通过 Hub 向该机器发送一条加密消息并接收返回的消息，然后输出 `latency_ms`。现在，您可以在该机器上[启动智能体](/docs/agents/start-an-agent/)。

## 如果出现问题 {#if-something-goes-wrong}

- **浏览器不显示页面，或者显示证书错误：**\ 检查 DNS 记录是否指向该服务器，以及端口 80 和 443 是否开放。`sudo journalctl -u caddy -n 50` 会显示 Caddy 没有获得证书的原因。
- **页面显示“Create the first administrator account”：**\ Hub 没有管理员。请立即创建账户，以免被其他人抢先创建。
- **Hub 无法启动：**\ 在服务器上，使用 `sudo -iu leapmux` 切换到 Hub 的账户。运行 `leapmux daemon hub status`，然后在[解决服务与容器问题](/docs/troubleshooting/services-and-containers/)中查找相应的消息。
- **Worker 无法启动，或者机器一直离线：**\ 在该机器上运行 `leapmux daemon worker status`，并参阅[解决机器与网络问题](/docs/troubleshooting/workers-and-network/)。

## 后续步骤 {#next-steps}

- [生产环境检查清单](/docs/self-hosting/production-checklist/)：了解在其他人使用 Hub 之前需要添加哪些内容。
- [升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)：创建第一个备份。
- [管理运行中的 Hub](/docs/self-hosting/admin-cli/)：为您的团队创建账户。
