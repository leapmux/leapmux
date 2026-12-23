---
title: "存取另一台機器上的服務"
description: "使用 LeapMux Desktop 或 leapmux tunnel 命令，在您自己電腦的連接埠上開啟另一台機器的資料庫、開發伺服器或 SSH。"
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

通道可以讓您在自己的電腦上使用另一台機器的連接埠。如果只有另一台機器可以連線至某項服務，您可以透過通道，將資料庫用戶端、指令碼或 `ssh` 連線至該服務。流量會以端對端加密經由 LeapMux 傳送，因此不需要在另一台機器上開放任何連接埠。

若要檢視另一台機器上的網頁，則不需要通道。請在該機器上開啟[瀏覽器分頁](/docs/workspace/browser/)，並在網址欄位中輸入連接埠，例如 `5173`。

## 選擇方式 {#choose-a-way}

| 目的 | 使用方式 |
| --- | --- |
| 使用滑鼠操作，而不輸入命令 | [LeapMux Desktop 中的 **Add Tunnel…**](#in-leapmux-desktop) |
| 在您的電腦上透過 shell 或指令碼開啟連接埠 | [`leapmux tunnel forward`](#from-a-shell) |
| 對位於防火牆後方的機器使用 `ssh` | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| 讓代理程式使用另一台機器的連接埠 | [在分頁中使用相同的命令](#from-a-tab-in-leapmux) |

在網頁瀏覽器中，選單沒有 **Add Tunnel…**，因為網頁無法在您的電腦上開啟連接埠。請改用命令。

## 在 LeapMux Desktop 中 {#in-leapmux-desktop}

1. 在左側邊欄的 **Workers** 區段中，在機器上按一下滑鼠右鍵，然後選取 **Add Tunnel…**。
2. 讓 **Port forwarding** 保持選取。
3. 在 **Target port** 中輸入服務的連接埠，例如 `5432`。
4. 如果服務在該機器上執行，請讓 **Target address** 保留為 `127.0.0.1`。如果服務位於該機器所在網路中的另一台電腦，請輸入該電腦的位址。
5. 按一下 **Create**。通道會顯示在機器下方，例如 `127.0.0.1:5432 → 127.0.0.1:5432`。
6. 將您的程式連線至您自己電腦上的 `127.0.0.1:5432`。

如果您的電腦已經使用此連接埠，請在 **Bind port** 中輸入未使用的連接埠。**Bind address** 只接受您自己的電腦，因為通道沒有密碼。若要對您的網路開放該連接埠，請使用[命令](#from-a-shell)。

若要結束通道，請在通道上按一下滑鼠右鍵，然後選取 **Delete…**。機器選單中的 **Delete All Desktop Tunnels…** 會結束所有通道。登出或結束 LeapMux Desktop 時，通道也會結束。

清單中可能會出現並非由您新增的通道。[瀏覽器分頁](/docs/workspace/browser/)中的 **Open in System Browser** 會新增一個通道，以顯示另一台機器的 `localhost` 頁面。該通道會一直保留，直到您刪除為止。

### 使用 SOCKS5 存取整個網路 {#reach-a-whole-network-with-socks5}

選取 **SOCKS5**，即可透過一個通道存取該機器所在網路中的多個位址。LeapMux 會在 `127.0.0.1:1080` 上開啟 SOCKS5 代理伺服器。請在您的程式中設定此代理伺服器，例如：

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## 從 shell 操作 {#from-a-shell}

您的電腦上需要有 `leapmux` 命令，而且必須已登入。請參閱[使用命令列](/docs/cli/cli-guide/)。請將 `db-box` 替換為您的機器名稱：

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

這 3 個部分依序是您電腦上的連接埠、該機器要連線的位址，以及該位址的連接埠。通道會保持開啟，直到您按 `Ctrl+C` 為止。如果第一個連接埠為 `0`，LeapMux 會選擇一個未使用的連接埠並輸出。

若為 SSH 設定中的機器，請以 `--ssh <host>` 取代 `--worker`。

該連接埠只對您電腦上的程式開放。若要對整個網路開放，請在前面加上位址，例如 `0.0.0.0:8080:127.0.0.1:3000`。通道沒有密碼，因此網路中的任何人都可以使用該服務。

### 透過 LeapMux 使用 SSH {#use-ssh-through-leapmux}

`leapmux tunnel connect` 會將程式直接連線至某個連接埠，而不占用您電腦上的連接埠。下列命令會讓您登入 `build-box` 的 SSH 伺服器，即使您本身無法連線至該機器：

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

此處的 `127.0.0.1` 是指該機器本身，因為連線是由 `build-box` 開啟。

## 從 LeapMux 的分頁操作 {#from-a-tab-in-leapmux}

分頁中的代理程式或指令碼可以執行相同的命令。此時連接埠會在執行該分頁的機器上開啟，而不是在您的電腦上。若要在您自己的電腦上開啟連接埠，請在 LeapMux 以外的 shell 中執行命令。

- 只有該機器上的程式可以使用該連接埠。LeapMux 會拒絕 `0.0.0.0` 之類的位址。
- 如果未指定 `--worker`，通道會連線至分頁所在的機器。
- 命令結束或分頁關閉時，通道就會結束。

**Workers** 區段會在通道所連線的機器下方顯示該通道。若要在此處結束通道，請在通道上按一下滑鼠右鍵，然後選取 **Stop…**。

## 如果發生問題 {#if-something-goes-wrong}

- **LeapMux 無法開啟連接埠：**\ 您電腦上的其他程式正在使用該連接埠。請選擇其他 **Bind port**，或變更命令中的第一個數字。
- **通道已開啟，但您的程式沒有收到回應：**\ 服務沒有執行，或使用其他位址。請在該機器的終端機中檢查。
- **「Stopped. Worker key changed.」：**\ 按一下 **Verify Worker Key**，並在接受之前[檢查機器的金鑰](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

## 相關頁面 {#related}

- [透過 SSH 新增機器](/docs/machines/ssh-hosts/)：先連接另一台機器。
- [通道命令](/docs/reference/commands/workers-and-events/#leapmux-tunnel)：所有旗標。
- [密碼學](/docs/security/cryptography/)：通道如何檢查另一台機器的金鑰。
