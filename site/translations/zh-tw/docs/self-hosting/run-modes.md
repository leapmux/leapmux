---
title: "執行模式"
description: "比較 leapmux 命令的 4 種模式：hub、worker、solo 與 dev。說明各模式執行哪些元件、誰必須登入，以及提供哪些功能。"
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

`leapmux` 命令有 4 種模式。模式決定機器上執行 LeapMux 的哪些元件，以及誰必須登入。本頁比較這些模式，供架設伺服器的人參考。

如果您只想了解如何執行供自己使用的 LeapMux，請改為參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

## 4 種模式 {#the-four-modes}

| 模式 | 執行的元件 | 用途 |
| --- | --- | --- |
| `hub` | 供使用者登入的伺服器，不含代理程式 | 團隊，或位於防火牆後方的自有機器 |
| `worker` | 執行代理程式與終端機的程式，會連線至 Hub | 存放程式碼的每台機器 |
| `solo` | 單一程式中的一個 Hub 與一個 Worker，供一個人使用 | 您自己的電腦 |
| `dev` | 單一程式中的一個 Hub 與一個 Worker，具備帳號功能 | 測試，或以一個容器執行所有元件 |

使用 `leapmux daemon <mode> start` 啟動模式，例如：

```bash
leapmux daemon hub start
```

`leapmux up` 與 `leapmux down` 是 `leapmux daemon solo start` 與 `leapmux daemon solo stop` 的簡寫。啟動後，LeapMux 會以[背景服務](/docs/self-hosting/services/)的形式執行。[在容器中](/docs/self-hosting/containers/)，則由變數 `LEAPMUX_MODE` 指定模式。

{{< callout type="warning" >}}
在 `hub` 或 `dev` 模式下，新的 Hub 屬於第一個開啟該 Hub 的人。這兩種模式預設也會在機器的所有網路上接聽。啟動 Hub 之前，請先[建立管理員](/docs/self-hosting/recover/#create-the-first-administrator)。
{{< /callout >}}

## 網路與登入 {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| 接聽位址 | `:4327`，所有網路 | 無 | `127.0.0.1:4327`，僅限這台電腦 | `:4327`，所有網路 |
| 在網頁瀏覽器中登入 | 使用帳號 | | 使用帳號 `solo` 的密碼，由您在第一次造訪時設定 | 使用帳號 |
| 在同一台電腦上透過本機 socket 登入 | 使用帳號 | | 無須登入 | 使用帳號 |
| 不重新啟動即可新增位址 | 否 | | 是，在 **Network Access** 中 | 否 |

只有執行 LeapMux 的作業系統帳號可以使用 `solo` 的本機 socket。LeapMux Desktop 在 Solo 模式下使用此 socket，且預設不會開放任何網路連接埠。若要從其他裝置存取 `solo` 執行個體，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

## 各模式的功能 {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| 內建 Worker，無須註冊 | 否 | 是 | 是 |
| [其他 Worker](/docs/machines/outbound-worker/) 也可以連線 | 是 | 是 | 是 |
| 多個帳號 | 是 | 否 | 是 |
| 新使用者可以自行註冊帳號 | 預設停用 | 否 | 預設啟用 |
| [密碼金鑰](/docs/security/authentication/)與[登入提供者](/docs/self-hosting/sign-in-providers/) | 是 | 否 | 是 |
| 電子郵件、帳號復原與機器人防護 | 是 | 否 | 是 |
| [應用程式存取權](/docs/self-hosting/app-authorization/) | 是 | 是 | 是 |
| [PostgreSQL、MySQL 與其他資料庫](/docs/self-hosting/configuration/) | 是 | 是 | 是 |

若有多人使用，請採用 `hub`，並在其他機器上執行 Worker。在 `dev` 模式下，代理程式與 Hub 使用相同的作業系統帳號執行，因此代理程式可以讀取 Hub 的資料庫與金鑰。

## 各模式的檔案 {#files-of-each-mode}

每種模式都有自己的設定檔與資料目錄：

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- 設定檔並非必要。如需說明，請參閱[設定](/docs/self-hosting/configuration/)。
- 在 `solo` 與 `dev` 模式下，資料目錄包含 `hub/` 與 `worker/` 兩個目錄。複製或移動資料時，請將兩者放在一起。
- 一個資料目錄只屬於一種模式。您無法使用 `solo` 的資料啟動 `hub`，也沒有任何命令可以轉換資料。

如需所有路徑的清單（包含 Windows 上的路徑），請參閱 [CLI 參考資料](/docs/reference/cli-reference/)。

## 相關頁面 {#related}

- [在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)：從頭到尾部署 `hub` 與兩個 Worker。
- [以服務方式執行](/docs/self-hosting/services/)：模式的啟動、狀態、記錄檔與設定。
- [設定選項參考資料](/docs/self-hosting/configuration-reference/)：各模式的所有選項。
- [`leapmux daemon`](/docs/reference/commands/daemon/)：各模式的所有命令與旗標。
