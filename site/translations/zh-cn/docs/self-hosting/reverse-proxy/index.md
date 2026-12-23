---
title: "反向代理"
description: "使用 Caddy、nginx、Traefik、HAProxy 或 Apache 为 LeapMux Hub 提供 HTTPS 地址：经过测试的配置文件、Hub 设置和检查方法。"
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Hub 本身不提供 HTTPS。请在其前面部署反向代理，用户和 Worker 将连接到 `https://hub.example.com`。本页为五种代理提供经过测试的配置文件。

如果您还没有代理，请使用 Caddy。它会自行获取和续签证书。

## 开始之前 {#before-you-start}

- **Hub 正在运行，并且已有管理员。**\ 第一个打开新 Hub 的人会成为其管理员。请在开放 Hub 访问之前创建您的账户，例如使用 [`leapmux recover create-admin`](/docs/self-hosting/recover/)。
- **在 Hub 拥有管理员之前，**\ 它只响应发往 IP 地址、`localhost`、其 `listen` 选项中的主机名以及其公开地址的请求。对于发往其他任何主机名的请求，Hub 都会返回状态码 `421`。
- **Hub 拥有自己的主机名，**\ 例如 `hub.example.com`，并且 DNS 记录指向您的服务器。`https://example.com/leapmux` 这样的路径无法使用。
- **服务器的防火墙已开放端口 80 和 443。**

对于 Solo 模式的 LeapMux，步骤相同。请先[设置密码](/docs/machines/phone-and-other-devices/)。如果没有密码，第一个访问者就可以设置密码。

## 设置 HTTPS {#set-up-https}

{{% steps %}}

### 将 Hub 绑定到环回地址 {#bind-the-hub-to-loopback}

不应让任何人绕过代理访问 Hub。将以下内容写入 Hub 的[配置文件](/docs/self-hosting/configuration/)，然后重启 Hub：

```yaml
listen:
  - "127.0.0.1:4327"
```

在 Solo 模式下，这是默认值。

### 配置代理 {#configure-the-proxy}

复制适用于您的代理的文件。每个代码块的标题是该文件在 Debian 和 Ubuntu 上的路径。将 `hub.example.com` 替换为您的主机名。

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 或更高版本。无需准备证书。

{{< config-file file="Caddyfile" lang="caddyfile" >}}

加载新文件：

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
请先获取证书，例如使用 [Certbot](https://certbot.eff.org/)。该文件使用 Certbot 的路径。

该文件需要 nginx 1.25.1 或更高版本。Debian 12 和 Ubuntu 24.04 提供的版本较旧。对于这类版本，请删除 `http2 on;` 一行，并将 `listen 443 ssl;` 改为 `listen 443 ssl http2;`。

{{< config-file file="nginx.conf" lang="nginx" >}}

检查并加载新文件：

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 或更高版本。第一个文件用于开放端口：

{{< config-file file="traefik.yml" lang="yaml" >}}

第二个文件用于将请求发送到 Hub。请更改文件末尾的证书路径：

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

重启 Traefik。

Traefik 也可以自行获取证书。在 `traefik.yml` 中定义证书解析器，在 router 上设置 `tls.certResolver`，并移除 `tls.certificates`。
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 或更高版本。请先获取证书。PEM 文件必须依次包含证书链和私钥。

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

检查并加载新文件：

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 或更高版本。请先获取证书，例如使用 [Certbot](https://certbot.eff.org/)。该文件使用 Certbot 的路径。

{{< config-file file="apache.conf" lang="apache" >}}

在 Debian 和 Ubuntu 上启用模块和站点：

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### 设置公开 URL、安全 Cookie 和受信任的代理 {#set-the-public-url-secure-cookies-and-trusted-proxies}

打开 `https://hub.example.com`，并以管理员身份登录。点击左上角的 **Menu** 按钮，然后选择 **Preferences…**。随后，按以下顺序更改 **Administration** 下的三项设置：

1. 在 **General** 中，将 **Public base URL** 设置为 `https://hub.example.com`。Hub 会在电子邮件和注册 Worker 的命令中使用它。从此时起，Hub 还会在该地址上使用安全 Cookie。此操作会使所有人退出登录，包括您自己。重新登录，然后再次打开偏好设置。
2. 在 **General** 中，开启 **Secure cookies**。此后，Hub 在其他所有地址上也会使用安全 Cookie。
3. 在 **Network Access** 中，找到 **Trusted reverse proxies**。点击 **Add → IP Address or Range**，然后输入 `127.0.0.1`。以同样的方式添加 `::1`，然后点击 **Apply**。此后，Hub 便能得知每个用户的真实地址。如果 Hub 在容器中运行，或者代理位于另一台机器上，请使用[其他部署方式](#other-setups)中的地址。

不要先设置受信任的代理。否则，该步骤会使所有通过代理使用 LeapMux 的人退出登录，包括您自己，而此时其他两项设置尚未保存。

如果没有看到这些页面，请点击 **Unlock Administration…**，然后验证您的身份。

{{< screenshot src="preferences-admin" alt="Administration 偏好设置中的 Network Access 页面，包含 Trusted reverse proxies 部分、有关提供方地址范围的警告、地址示例，以及 Add、Cancel 和 Apply 按钮" caption="在 Trusted reverse proxies 下添加代理的地址。" >}}

也可以使用 `leapmux` 命令完成相同的操作。该命令需要[以管理员权限登录](/docs/self-hosting/admin-cli/)：

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

本页中的配置文件会写入 `X-Forwarded-For`，Hub 默认读取该标头。如果您的代理写入 `Forwarded`，请先选择该标头，再添加受信任的代理。请参阅 [Hub 如何读取标头](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)。

### 验证 HTTPS 和 HTTP/2 {#verify-https-and-http2}

在另一台电脑上运行以下命令。命令输出 `2 200`，表示 Web 应用通过 HTTP/2 作出响应。

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### 通过代理注册并启动 Worker {#register-and-start-a-worker-through-the-proxy}

使用 `--hub https://hub.example.com` [注册一个 Worker](/docs/machines/outbound-worker/)，然后启动它。它会显示在 **Workers** 分区中，并带有绿色圆点。在该 Worker 上打开一个终端：如果看到 shell 提示符，说明 WebSocket 连接也正常工作。

{{% /steps %}}

## 代理必须满足的要求 {#what-the-proxy-must-do}

如果使用其他代理或更改了配置文件，请遵守以下规则：

- **转发 `/ws/` 下的 WebSocket 连接。**\ 实时更新、终端和 Worker 都使用这些连接，并且连接会保持打开数小时。
- **至少等待 1 分钟**再关闭没有数据传输的连接。Hub 每 10 秒发送一次 ping，因此正常的连接绝不会静默这么久。
- **保留 `Host` 标头。**\ 如果 WebSocket 的 `Host` 与浏览器中的地址不同，Hub 会拒绝该连接。
- **移除来自客户端的 `Forwarded` 和 `X-Forwarded-*` 标头，**\ 并根据实际连接重新设置。否则，客户端可以发送虚假地址。
- **允许最大 16 MiB 的请求。**\ nginx 的默认值为 1 MiB，因此配置文件关闭了该限制。Hub 有自己的限制。
- **使用 HTTP/1.1 连接 Hub。**\ 浏览器可以使用 HTTP/2 连接代理。

## 其他部署方式 {#other-setups}

- **使用 443 以外的端口：**\ 将端口添加到 `public_url`，例如 `https://hub.example.com:8443`。对于 nginx，还要将 `proxy_set_header Host` 一行中的 `$host` 替换为 `$http_host`，因为 `$host` 不包含端口。
- **代理位于另一台机器上：**\ 让 Hub 监听私有地址，并将该地址写入代理的配置文件。将代理的地址添加到受信任的代理中。两者之间的连接未加密，因此请使用专用网络。
- **Hub 在容器中运行：**\ 不要更改 Hub 的 `listen` 选项，并使用 `-p 127.0.0.1:4327:4327` 发布端口。Hub 会将 Docker 网络的网关视为代理。请信任该地址，例如 `172.17.0.1`。命令 `docker network inspect bridge` 会将其显示为 `Gateway`。使用 Compose 时，请改为检查网络 `<project>_default`。
- **代理前面还有 Cloudflare 或 CloudFront：**\ 在信任提供方的地址之前，请先阅读[受信任的反向代理](/docs/self-hosting/configuration/#trusted-reverse-proxies)。

## 如果出现问题 {#if-something-goes-wrong}

- **页面可以加载，但终端和实时更新无法正常工作：**\ 请参阅[页面可以加载，但终端无法连接](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect)。
- **Worker 反复连接又断开：**\ 请参阅[机器显示为离线](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)。
- **需要反复登录：**\ 请参阅 [Hub 在代理后面时，我需要反复登录](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy)。

## 相关页面 {#related}

- [在自己的服务器上托管 Hub](/docs/guides/host-a-hub/)：从一台空服务器到两个 Worker 的完整过程。
- [生产环境检查清单](/docs/self-hosting/production-checklist/)：除 HTTPS 之外，供团队使用的 Hub 需要满足的条件。
- [健康检查端点](/docs/self-hosting/configuration-reference/#health-endpoints)：供负载均衡器或可用性检查使用的路径。
