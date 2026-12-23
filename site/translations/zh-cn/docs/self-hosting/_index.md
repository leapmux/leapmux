---
title: "自托管"
description: "为团队或自己的多台机器运行 LeapMux Hub：完成部署、通过 HTTPS 提供访问、管理账户和 Worker，以及备份和升级。"
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

本部分面向负责运行 Hub 的人员。Hub 是供团队或您自己的多台机器连接的服务器。如果您通过 LeapMux Desktop 或 `leapmux up` 在单台电脑上使用 LeapMux，则无需阅读本部分。

请从[在自己的服务器上托管 Hub](/docs/guides/host-a-hub/) 开始。该指南从一台空服务器起步，最终部署好一个启用 HTTPS 的 Hub 和两个 Worker。然后，在其他人登录之前，对照[生产环境检查清单](/docs/self-hosting/production-checklist/)进行检查。

## 部署并运行 Hub {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="生产环境检查清单" icon="check-circle" subtitle="团队使用 Hub 之前必须满足的条件。" >}}
  {{< card link="/docs/self-hosting/run-modes/" title="运行模式" icon="server" subtitle="hub、worker、solo 和 dev 各自运行什么，以及谁必须登录。" >}}
  {{< card link="/docs/self-hosting/services/" title="作为服务运行" icon="play" subtitle="登录时或开机时启动、状态、日志和已保存的设置。" >}}
  {{< card link="/docs/self-hosting/containers/" title="在容器中运行" icon="cube" subtitle="Docker 与 Compose、包含智能体的自定义镜像，以及容器用户。" >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="升级、备份与移除" icon="refresh" subtitle="保存数据、安装新版本，以及退回旧版本。" >}}
{{< /cards >}}

## 配置 Hub {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="配置" icon="cog" subtitle="在哪里设置选项、哪个值生效，以及选择哪种数据库。" >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="配置参考" icon="document-text" subtitle="所有选项、设置、健康检查端点和指标。" >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="反向代理" icon="globe-alt" subtitle="使用 Caddy、nginx、Traefik、HAProxy 或 Apache 提供 HTTPS。" >}}
{{< /cards >}}

## 管理用户和机器 {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="管理 Worker" icon="chip" subtitle="通过脚本注册机器，以及迁移或移除机器。" >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Worker 上的浏览器支持" icon="desktop-computer" subtitle="配置机器，使其支持浏览器标签页。" >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="登录提供方" icon="key" subtitle="使用 GitHub、Google、Apple 或公司账户登录。" >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="应用授权" icon="shield-check" subtitle="决定哪些应用可以向您的用户请求访问权限。" >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="管理运行中的 Hub" icon="terminal" subtitle="创建账户、终止会话和颁发令牌。" >}}
  {{< card link="/docs/self-hosting/recover/" title="恢复访问权限" icon="support" subtitle="创建首个管理员，或在无人能登录时恢复访问。" >}}
{{< /cards >}}

向其他人开放 Hub 之前，还请阅读[信任模型](/docs/security/trust-model/)。该页面说明了 Hub 能够看到哪些内容。

## 在哪里进行各项更改 {#where-to-change-what}

LeapMux 提供三种管理途径。应用和 `leapmux admin` 要求 Hub 正在运行，并且有能够登录的管理员。`leapmux recover` 对这两者都没有要求，它在服务器上直接处理 Hub 的文件。

| 任务 | 在应用中 | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| 更改 Hub 的设置，例如账户注册、电子邮件和限制 | **Preferences → Administration** | `settings`、`captcha`、`rate-limit` | 不支持 |
| 查看监听地址 | 仅限 `solo` 模式：**Network Access** | `network status` | 不支持 |
| 设置登录提供方 | 不支持 | `idp` | 不支持 |
| 管理面向所有用户的应用 | **Hub-Wide Apps** | `app` | 不支持 |
| 创建、更改和删除账户 | 不支持 | `user` | `create-admin`（用于创建首个管理员）和 `reset-password` |
| 撤销其他人的会话和令牌 | 不支持 | `session`、`api-token`、`delegation-token` | 不支持 |
| 管理 Worker 和注册密钥 | 仅限您自己的，在 **Workers** 分区中 | `worker`（可管理所有用户的 Worker 和注册密钥） | 不支持 |
| 更改加密密钥 | 不支持 | 不支持 | `encryption-key` |
| 检查或更新数据库架构 | 不支持 | 不支持 | `db` |

在 `hub` 和 `dev` 模式下，请在[配置文件](/docs/self-hosting/configuration/)中更改监听地址。
