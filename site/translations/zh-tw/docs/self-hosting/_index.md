---
title: "自架"
description: "為團隊或您自己的機器執行 LeapMux Hub：完成部署、透過 HTTPS 對外提供服務、管理帳號與 Worker，以及備份與升級。"
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

本區段適用於執行 Hub 的人。Hub 是供團隊或您自己的機器連線的伺服器。如果您透過 LeapMux Desktop 或 `leapmux up` 在單一電腦上使用 LeapMux，則不需要閱讀本區段。

請從[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/) 開始。該指南會從一台全新的伺服器開始，逐步架設出具備 HTTPS 與兩個 Worker 的 Hub。接著，在其他人登入之前，請依照[正式環境檢查清單](/docs/self-hosting/production-checklist/)逐項確認。

## 部署並執行 Hub {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="正式環境檢查清單" icon="check-circle" subtitle="團隊開始使用 Hub 之前必須符合的條件。" >}}
  {{< card link="/docs/self-hosting/run-modes/" title="執行模式" icon="server" subtitle="hub、worker、solo 與 dev 各自執行哪些元件，以及誰必須登入。" >}}
  {{< card link="/docs/self-hosting/services/" title="以服務方式執行" icon="play" subtitle="登入時或開機時啟動、狀態、記錄檔與儲存的設定。" >}}
  {{< card link="/docs/self-hosting/containers/" title="在容器中執行" icon="cube" subtitle="Docker 與 Compose、含有代理程式的自訂映像檔，以及容器的使用者。" >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="升級、備份與移除" icon="refresh" subtitle="備份資料、安裝新版本，以及回到舊版本。" >}}
{{< /cards >}}

## 設定 Hub {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="設定" icon="cog" subtitle="在哪裡設定選項、哪個值優先，以及該選擇哪種資料庫。" >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="設定選項參考資料" icon="document-text" subtitle="所有選項、設定、健康檢查端點與指標。" >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="反向代理" icon="globe-alt" subtitle="使用 Caddy、nginx、Traefik、HAProxy 或 Apache 提供 HTTPS。" >}}
{{< /cards >}}

## 管理人員與機器 {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="管理 Worker" icon="chip" subtitle="透過指令碼註冊機器，以及移動或移除機器。" >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Worker 上的瀏覽器支援" icon="desktop-computer" subtitle="為瀏覽器分頁準備機器。" >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="登入提供者" icon="key" subtitle="使用 GitHub、Google、Apple 或公司帳號登入。" >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="應用程式授權" icon="shield-check" subtitle="決定哪些應用程式可以向使用者要求存取權。" >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="管理執行中的 Hub" icon="terminal" subtitle="建立帳號、結束工作階段與核發權杖（token）。" >}}
  {{< card link="/docs/self-hosting/recover/" title="復原存取權" icon="support" subtitle="建立第一位管理員，或在沒有人能登入時解決問題。" >}}
{{< /cards >}}

將 Hub 開放給其他人之前，也請閱讀[信任模型](/docs/security/trust-model/)，其中說明 Hub 看得到哪些內容。

## 各項管理工作的操作位置 {#where-to-change-what}

LeapMux 提供 3 種管理途徑。使用應用程式或 `leapmux admin` 時，Hub 必須正在執行，且必須有一位能夠登入的管理員。`leapmux recover` 則不需要這兩項條件，而是在伺服器上直接處理 Hub 的檔案。

| 工作 | 在應用程式中 | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| 變更 Hub 的設定，例如註冊帳號、電子郵件與各項限制 | **Preferences → Administration** | `settings`、`captcha`、`rate-limit` | 否 |
| 查看接聽位址 | 僅限 `solo` 模式：**Network Access** | `network status` | 否 |
| 設定登入提供者 | 否 | `idp` | 否 |
| 管理適用於所有使用者的應用程式 | **Hub-Wide Apps** | `app` | 否 |
| 建立、變更與刪除帳號 | 否 | `user` | `create-admin`（建立第一位管理員）與 `reset-password` |
| 結束其他人的工作階段，並撤銷其權杖 | 否 | `session`、`api-token`、`delegation-token` | 否 |
| 管理 Worker 與註冊金鑰 | 僅限您自己的項目，位於 **Workers** 區段 | 使用 `worker` 管理所有使用者的項目 | 否 |
| 變更加密金鑰 | 否 | 否 | `encryption-key` |
| 檢查或更新資料庫 schema | 否 | 否 | `db` |

在 `hub` 與 `dev` 模式下，接聽位址要在[設定檔](/docs/self-hosting/configuration/)中變更。
