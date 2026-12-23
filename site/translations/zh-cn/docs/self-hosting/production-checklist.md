---
title: "生产环境检查清单"
description: "在团队使用 LeapMux Hub 之前检查以下各项：账户、数据库、管理员、HTTPS、登录、Worker、备份和监控。"
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

在其他人使用您的 Hub 之前，请逐项检查此清单。每一项都说明必须满足的条件，并链接到相应的说明页面。

如果您还没有 Hub，请从[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/) 开始。按照该指南操作，即可完成标有“指南中已完成”的各项。前三个部分的顺序很重要，因为没有管理员的新 Hub 归第一个打开它的人所有。

```mermaid
flowchart LR
    People["浏览器、LeapMux Desktop<br/>和 leapmux 命令"]
    Workers["Worker"]
    subgraph Server["Hub 所在的服务器"]
        Proxy["反向代理<br/>端口 80 和 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("数据库和<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

所有连接都经过代理，Worker 也不例外。Worker 无需开放端口，并且任何人都无法绕过代理访问 Hub。

## 准备服务器 {#prepare-the-server}

- [ ] **账户：**\ Hub 以专用账户运行，绝不以 `root` 身份运行。该账户仅在安装、启动或重启服务时需要 `sudo`，并且您在此后移除了该权限。（指南中已完成）
- [ ] **数据库：**\ 对于单台服务器，SQLite 已经足够。如果需要托管备份，请选择 PostgreSQL。LeapMux 没有可以在日后迁移数据的命令。请参阅[选择数据库](/docs/self-hosting/configuration/#choose-a-database)。
- [ ] **地址：**\ 配置文件中的 `listen` 为 `127.0.0.1:4327`，因此只有代理能够访问 Hub。（指南中已完成）
- [ ] **磁盘上的机密信息：**\ 如果配置文件包含数据库密码，则该文件的权限为 `0600`。LeapMux 会自行保护 `encryption.key`。

## 开放 Hub 访问之前 {#before-the-hub-is-reachable}

- [ ] **管理员：**\ 首个管理员已存在。使用 [`leapmux recover create-admin`](/docs/self-hosting/recover/) 创建。如果配置文件指定了其他数据库或数据目录，请添加 `--config <file>`。（指南中已完成）
- [ ] **启动方式：**\ 服务使用 `--startup=boot`。将服务器重启一次，并使用 `leapmux daemon hub status` 确认 Hub 已恢复运行。请参阅[作为服务运行](/docs/self-hosting/services/)。（指南中已完成）

## HTTPS {#https}

- [ ] **代理：**\ Hub 拥有自己的主机名并启用了 HTTPS，且代理会阻止对 `/metrics` 的访问。请参阅[反向代理](/docs/self-hosting/reverse-proxy/)。（指南中已完成）
- [ ] **Hub 的设置：**\ 您已[按此顺序](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)设置 **Public base URL**、**Secure cookies** 和 **Trusted reverse proxies**。如果没有设置最后一项，Hub 看到的每个用户的地址都是代理的地址，因此一个人多次输错密码就可能导致所有人都无法登录。（指南中已完成）

## 人员 {#people}

- [ ] **账户：**\ 您已决定用户如何获得账户。账户注册默认关闭。可以[自行创建账户](/docs/self-hosting/admin-cli/)、使用[登录提供方](/docs/self-hosting/sign-in-providers/)，或在 **Preferences → Administration → Sign-Up & Access** 中开启 **Open sign-up**。
- [ ] **第二个管理员：**\ `leapmux admin user grant-admin <user>` 可以将管理员权限授予另一个人，以备第一个管理员不在时使用。
- [ ] **电子邮件：**\ 如果必须让用户能够自行找回丢失的密码，则 Hub 已设置为可以发送电子邮件。请在 **Preferences → Administration → Email (SMTP)** 中设置 **SMTP relay**。
- [ ] **安全：**\ 您已阅读[管理员检查清单](/docs/security/authentication/)和 [Hub 能够看到的内容](/docs/security/trust-model/)。
- [ ] **Worker：**\ 每个人[注册自己的 Worker](/docs/machines/outbound-worker/)，因为一个 Worker 只为一个账户服务。在服务器上，每个 Worker 都使用 `--startup=boot`。
- [ ] **智能体的权限：**\ 没有 Worker 以 `root` 身份运行。每个 Worker 的账户都不能免密码使用 `sudo`，否则该机器上的所有智能体都[可以成为 `root`](/docs/security/trust-model/#what-an-agent-can-reach)。（指南中已完成）

## 运维 {#operation}

- [ ] **备份：**\ 有一项作业会同时复制数据库和 `encryption.key`，并将副本加密后存储在另一台机器上。您已还原过一份副本作为测试。智能体的对话不在 Hub 上，因此还要备份 Worker。请参阅[升级、备份与移除](/docs/self-hosting/upgrade-backup-remove/)。
- [ ] **可用性：**\ 监控程序会请求 [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)，并在响应不是 `200` 时向您发出警报。这是必要的，因为 [LeapMux 不会在崩溃后重新启动服务](/docs/self-hosting/services/#after-a-crash)。
- [ ] **指标：**\ Prometheus 在服务器上读取 `http://127.0.0.1:4327/metrics`。请优先关注以下指标：
  - `leapmux_active_workers`：已连接的 Worker 数量
  - `leapmux_connections_refused_total`：Hub 拒绝的连接数，例如因用户达到上限而拒绝的连接
  - `leapmux_sendq_pool_overcommits_total`：如果持续增长，说明[慢速连接的内存](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)过小
- [ ] **日志：**\ Hub 保留本次启动以及之前 10 次启动的日志，[每次启动最多 12 MiB](/docs/self-hosting/services/#check-status-and-logs)。如果需要更多日志，请在另一个系统上收集。

## 测试部署结果 {#test-the-result}

在您自己的电脑上运行以下命令，并将其中的主机名替换为您的 Hub 的主机名：

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

第一条命令输出 `ok`。第二条命令输出 `404` 或 `403`。最后一条命令输出消息往返 Worker 所需的时间。

## 相关页面 {#related}

- [解决服务与容器问题](/docs/troubleshooting/services-and-containers/)：Hub 无法启动或无法访问。
- [在容器中运行](/docs/self-hosting/containers/)：使用 Docker 或 Compose 运行同样的 Hub。
- [配置参考](/docs/self-hosting/configuration-reference/)：所有配置键、健康检查端点和指标。
