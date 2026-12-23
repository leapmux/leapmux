---
title: "SSH 選項與主機金鑰"
description: "在 LeapMux 中設定 SSH 機器的使用者、連接埠、金鑰、資料夾、傳輸方式與程式來源，並了解 LeapMux 接受哪些 SSH 主機金鑰。"
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

本頁說明 LeapMux [透過 SSH 連線](/docs/machines/ssh-hosts/)的機器有哪些選項，以及其主機金鑰的規則。大多數機器不需要設定任何選項，因為 LeapMux 會讀取您的 `~/.ssh/config`。

`ssh` 是由一個 Worker 為您執行。本頁將該 Worker 稱為閘道。在 Solo 模式中，閘道就是您自己的電腦。如果採用其他部署方式，請參閱[選擇執行 ssh 的機器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

## 進階選項 {#advanced-options}

在 **Connect SSH Host** 表單中，按一下 **Advanced Options**。若要開啟已儲存機器的表單，請在 **Workers** 區段中，從該機器的選單選取 **Edit SSH Host…**。空白的欄位會使用 `~/.ssh/config` 中的值。

| 選項 | 作用 | 預設值 |
| --- | --- | --- |
| **User**、**Port**、**ProxyJump** | 取代 SSH 設定中的值 | |
| **Identity file** | 要使用的私密金鑰。該金鑰必須位於 `~/.ssh` 中。 | |
| **Remote dir** | LeapMux 在該機器上存放程式與資料的位置 | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [LeapMux 將程式傳送至該機器的方式](#binary-source) | **Auto** |
| **Transport** | [機器連線至 Hub 的方式](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | 每次啟動 LeapMux 後連接該機器 | 關閉 |
| **Forward local SSH agent** | 讓該機器上的程式使用您的 SSH 金鑰。請只用於您信任的機器。 | 關閉 |
| **Require non-interactive SSH only** | 絕不詢問密碼或密碼片語（passphrase） | 關閉 |

## 傳輸方式 {#transport}

傳輸方式是指機器與 Hub 之間的路徑。Hub 是 LeapMux 中負責傳遞訊息的元件。**Auto** 一律使用 **SSH bridge**。

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| 流量的路徑 | 經由 SSH 連線 | 從機器到 Hub |
| 機器必須可以連線的對象 | 無 | Hub 的 HTTP 或 HTTPS 位址 |
| 閘道關機時 | 您無法連線至該機器 | 您仍可連線至該機器 |
| 執行 **Disconnect SSH** 之後 | 機器處於離線狀態 | 機器仍在線上 |

如果您使用伺服器上的 Hub、機器可以開啟該 Hub 的位址，而且您希望在閘道關機時仍可連線至該機器，請選取 **Direct**。

### Solo 模式中的 Direct {#direct-in-solo-mode}

在 Solo 模式中，請保留 **Auto**。此模式的 Hub 是在您自己的電腦上執行，因此該電腦關機時，您無法連線至機器。使用 **Direct** 也無法改變這一點。

如果您仍要使用 **Direct**，請先為您的電腦設定一個機器可以開啟的位址：

1. [新增網路位址](/docs/machines/phone-and-other-devices/)，並確認機器可以連線至該位址。請選取單一位址，而不是 **All interfaces**。
2. 如果您使用 `leapmux up`，或新增了多個位址，請開啟 **Preferences → Administration → General**。將 **Public base URL** 設定為供該機器使用的位址，例如 `http://192.168.1.20:4327`。

如果沒有完成這些步驟，機器就不會收到位址，或只會收到包含 `127.0.0.1` 或 `localhost` 的位址。這樣的位址只能在您自己的電腦上使用，因此機器永遠不會上線。

## 程式來源 {#binary-source}

LeapMux 需要在該機器上使用自己的程式。**Auto** 會使用第一個可行的來源：

1. LeapMux 先前放置在該機器上的相同版本副本
2. 該機器上安裝的相同版本 `leapmux` 命令
3. 閘道的程式（如果兩台機器的系統相同）
4. 下載發行版，由該機器自行下載，或由閘道下載

其他選項會限制程式的來源：

| 選項 | LeapMux 使用的程式 |
| --- | --- |
| **Upload** | 先前的副本。如果沒有副本，則由閘道傳送程式，因此該機器不需要存取網際網路。 |
| **Download** | 先前的副本。如果沒有副本，則由該機器自行下載發行版。 |
| **Existing** | 僅使用該機器上安裝的 `leapmux` 命令。其版本必須與閘道上的 LeapMux 相同。 |

[更新](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)之後，即使您變更 **Binary source**，LeapMux 仍會為此機器保留更新後的程式。若要取代該程式，請在 LeapMux 以外的終端機中執行 `leapmux ssh update <host>`。

## 主機金鑰 {#host-keys}

主機金鑰可以證明伺服器就是您預期的機器。閘道的 SSH 設定中的 `StrictHostKeyChecking`，決定 LeapMux 如何處理新的金鑰與已變更的金鑰：

| 設定 | 新的金鑰 | 已變更的金鑰 |
| --- | --- | --- |
| `ask` 或 `yes`，未設定時也相同 | LeapMux 會詢問您 | 拒絕 |
| `accept-new` | 接受 | 拒絕 |
| `no` 或 `off` | 接受 | 接受，但此時 SSH 會拒絕使用密碼與 agent forwarding |

當 LeapMux 詢問您是否接受新的金鑰時，請先[比對指紋](/docs/machines/ssh-hosts/#check-the-key-of-the-machine)再接受。當 LeapMux 拒絕已變更的金鑰時，請依照 [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed) 中的步驟進行。

## 相關頁面 {#related}

- [透過 SSH 新增機器](/docs/machines/ssh-hosts/)：連接、中斷連線與更新機器。
- [解決機器與網路問題](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)：SSH 連線的錯誤訊息。
- [信任模型](/docs/security/trust-model/#machines-over-ssh)：遭入侵的 Hub 可以透過閘道進行的操作。
- [SSH 命令](/docs/reference/commands/workers-and-events/#leapmux-ssh)：這些選項的旗標。
