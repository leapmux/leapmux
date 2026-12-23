---
title: "新增無法透過 SSH 存取的機器"
description: "在位於防火牆後方的機器、Windows 機器或全天候運作的伺服器上執行代理程式：向您的 Hub 註冊機器，並在該機器上啟動 LeapMux。"
type: docs
weight: 5
source_blob: 72e78e35414bfa2bbfbb623924dbd7cc7a36f59d
---

您可以新增無法使用 `ssh` 連線的機器，例如辦公室的工作站或 Windows 電腦。您需要在該機器上安裝 LeapMux，然後由機器自行連線至您的 Hub。您不需要在該機器上開放任何連接埠。

如果伺服器在您自己的電腦關機時仍必須可以存取，也請使用此方式。如果您可以使用 `ssh` 連線至該機器，[透過 SSH 新增](/docs/machines/ssh-hosts/)會更簡便。

```mermaid
flowchart LR
  You["您的電腦或手機"]
  Hub["您的 Hub"]
  Machine["新機器"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

雙方都會連線至 Hub，由 Hub 在兩者之間傳遞加密的流量。該機器屬於新增該機器的 LeapMux 帳號。其他使用者都無法使用該機器，即使是管理員也不行，因此每個人都要新增自己的機器。

## 開始之前 {#before-you-start}

- **機器可以連線的 Hub。**\ 可以是下列兩者之一：
  - **伺服器上的 Hub：**\ 您必須在該 Hub 擁有帳號。即使您自己的電腦已關機，也可以使用新機器。如需架設方式的說明，請參閱[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)。
  - **您自己電腦上的 LeapMux：**\ 必須以 Solo 模式執行。請先[新增網路位址](/docs/machines/phone-and-other-devices/)，讓新機器可以開啟該位址。只有在您的電腦上執行 LeapMux 時，才能使用新機器。
- 新機器上的 **`leapmux` 命令**。請參閱[安裝 LeapMux](/docs/getting-started/installation/)。安裝指令碼會指示您執行 `leapmux up`。請勿在該機器上執行此命令，因為這會啟動第二個 LeapMux。
- 新機器上的**程式開發代理程式**，例如 `claude` 或 `codex`，且您已在該機器上登入該代理程式。
- **不是 `root` 的作業系統帳號，**\ 且該帳號無法在不輸入密碼的情況下使用 `sudo`。代理程式可以執行該帳號能執行的所有操作。如需檢查帳號的方式，請參閱[代理程式可存取的範圍](/docs/security/trust-model/#what-an-agent-can-reach)。

在新機器上確認 Hub 有回應。請填入您自己的 Hub 的位址。在 Windows 上，請以 `curl.exe` 取代 `curl`：

```bash
curl -sI https://hub.example.com/
```

## 新增機器 {#add-the-machine}

{{% steps %}}

### 取得命令 {#get-the-commands}

在 LeapMux 中，按一下左側邊欄 **Workers** 區段中的 **+**，**Register Worker** 就會開啟。輸入 **Worker name**，例如 `gpu-box`。若為 Windows，請選取 **PowerShell**。

{{< screenshot src="register-worker-dialog" alt="Register Worker 對話方塊，包含 Worker name 欄位、POSIX 與 PowerShell 的選項，以及用於註冊 Worker 與啟動 Worker 的命令各一個" caption="對話方塊會顯示要在新機器上執行的兩個命令。" >}}

在完成最後一個步驟之前，請讓對話方塊保持開啟。第一個命令包含註冊金鑰，該金鑰只能使用一次，有效期間為 5 分鐘。對話方塊開啟期間會延長此時間。關閉對話方塊之後，金鑰就會失效。

### 註冊機器 {#register-the-machine}

複製第一個命令，並在新機器上執行。PowerShell 的命令比較長。若為其他 shell，命令如下所示：

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --registration-key '<key>' --name 'gpu-box'
```

在 Solo 模式中，請檢查 `--hub` 後面的位址。如果其中包含 `127.0.0.1` 或 `localhost`，請替換為您電腦的網路位址，例如 `http://192.168.1.20:4327`。

Hub 認得該機器後，命令會輸出 `Worker registered.`。如果無法連線至 Hub，命令會持續重試，最長 5 分鐘。

### 在機器上啟動 LeapMux {#start-leapmux-on-the-machine}

在該機器上執行第二個命令：

```bash
leapmux daemon worker start
```

命令會詢問兩個問題：

1. **LeapMux 的啟動時機：**\ 按 `Enter` 接受建議的答案。在個人電腦上，LeapMux 就會在您登入時啟動。在沒有桌面的 Linux 伺服器上，LeapMux 會隨機器一起啟動，並在沒有人登入時持續執行。如果您希望在其他機器上也採用這種方式，請輸入 `2`。
2. **是否安裝服務：**\ 輸入 `y`。只按 `Enter` 不會變更任何內容。

在 Windows 上，命令接著會要求輸入您的帳號密碼。在 macOS 與 Linux 上，如果 LeapMux 會隨機器一起啟動，`sudo` 可能會要求輸入您的密碼。

{{< callout type="warning" >}}
如果在命令前面加上 `sudo`，LeapMux 及其所有代理程式都會以 `root` 執行。請勿這麼做。
{{< /callout >}}

### 確認機器已上線 {#check-that-it-is-online}

LeapMux 中的對話方塊現在會顯示「gpu-box is online」。按一下 **Close**。該機器在 **Workers** 中會顯示綠色圓點。

### 在該機器上開啟代理程式 {#open-an-agent-there}

啟動新的代理程式。在 launcher 中，按一下顯示機器名稱的按鈕，然後在 **Worker** 選單中選取新機器。接著選取該機器上的資料夾，輸入訊息，然後按一下 **Send**。

{{% /steps %}}

發生網路故障或重新啟動之後，機器會自動重新連線。

## 從命令列操作 {#from-the-command-line}

您也可以在自己電腦的 shell 中建立金鑰。請登入一次，然後建立金鑰。在 Solo 模式中，請省略第一個命令：

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker key create
```

使用此金鑰，在新機器上執行上述步驟中的兩個命令。接著檢查連線，並啟動代理程式。請將資料夾替換為新機器上的儲存庫。如果您有多個 workspace，請加上 `--workspace <title>`：

```bash
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

若要準備多台機器，請參閱[透過指令碼註冊](/docs/self-hosting/managing-workers/#register-from-a-script)。

## 如果發生問題 {#if-something-goes-wrong}

### 註冊失敗時 {#when-registration-fails}

如果第一個命令在輸出結果之前停止，例如在按下 `Ctrl+C` 或網路故障之後，請再次執行。使用相同的命令即可，使用含有新金鑰的命令也可以。如果 Hub 已經註冊該機器，LeapMux 會完成該次註冊，而不會使用新金鑰。

| 訊息內容 | 原因 | 處理方式 |
| --- | --- | --- |
| 「registration key invalid or already consumed」 | 金鑰已有人使用、金鑰已過期，或對話方塊已關閉。 | 再次開啟對話方塊，並執行新的命令。 |
| 「a pending registration for Hub … exists」 | 先前對另一個 Hub 的註冊嘗試沒有完成。 | 若要捨棄該次註冊，請刪除訊息中顯示的檔案，然後再次執行命令。若要完成該次註冊，請以另一個 Hub 的位址與金鑰執行命令。 |
| 「this worker is already registered」 | 該機器已經註冊。 | 在該機器上啟動 LeapMux，或[重新註冊](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)。 |
| 「this account already has … workers registered」 | 您已達到 Hub 的上限。 | [移除舊機器](/docs/machines/workers/#remove-a-machine)，或請管理員提高[上限](/docs/self-hosting/configuration/#limits-for-each-user)。 |

### 機器未啟動或一直離線時 {#when-the-machine-does-not-start-or-stays-offline}

- **在 Linux 上，啟動命令拒絕使用「登入時啟動」：**\ 「登入時啟動」需要作用中的桌面工作階段。請再次執行命令，並選擇 `2`。
- **啟動命令顯示「the Worker is unregistered」：**\ 您是以另一個帳號或透過 `sudo` 註冊該機器。請參閱 [Worker 未註冊](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered)。
- **機器一直離線：**\ 在該機器上執行 `leapmux daemon worker status`，並依照[離線機器的檢查步驟](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)進行。

## 相關頁面 {#related}

- [您的機器（Worker）](/docs/machines/workers/)：每台機器的狀態，以及如何停止、重新啟動或移除機器。
- [管理 Worker](/docs/self-hosting/managing-workers/)：機器上的檔案，以及如何將機器移至另一個 Hub。
- [以服務方式執行](/docs/self-hosting/services/)：該機器上的啟動方式、狀態與記錄檔。
- [存取另一台機器上的服務](/docs/machines/tunnels/)：開啟此機器的資料庫或開發伺服器。
