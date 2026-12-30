---
title: "新增無法透過 SSH 存取的機器"
description: "在位於防火牆後方的機器、Windows 機器或全天候運作的伺服器上執行代理程式：向您的 Hub 註冊機器，並在該機器上啟動 LeapMux。"
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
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

{{< screenshot src="register-worker-dialog" alt="Register Worker 對話方塊，包含 Worker name 欄位、POSIX 與 PowerShell 的選項、用於註冊機器的命令、用於輸入該命令所顯示代碼的欄位，以及用於啟動 Worker 的命令" caption="對話方塊會顯示設定新機器的 3 個步驟。" >}}

第一個命令不包含任何機密資訊，因此您可以用任何方式將該命令傳送至該機器。

### 在機器上執行命令 {#run-the-command-on-the-machine}

複製第一個命令，並在新機器上執行。PowerShell 的命令比較長。若為其他 shell，命令如下所示：

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

在 Solo 模式中，請檢查 `--hub` 後面的位址。如果其中包含 `127.0.0.1` 或 `localhost`，請替換為您電腦的網路位址，例如 `http://192.168.1.20:4327`。

命令會輸出一個位址與一組 6 個字元的代碼，然後等待核准。如果無法連線至 Hub，命令會持續重試，最長 5 分鐘。

### 核准代碼 {#approve-the-code}

在對話方塊中輸入代碼，或在您已登入的瀏覽器中開啟該位址。LeapMux 會顯示機器的 IP 位址與提出要求的時間。確認這些資訊與您的機器相符，然後按一下 **Approve**。LeapMux 可能會先要求您[證明身分](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。

{{< callout type="warning" >}}
請只核准您自己執行的命令。絕不可核准其他人傳送給您的代碼。核准後，該機器會成為您的 Worker，並且可以存取您的工作空間與您的其他機器。
{{< /callout >}}

命令接著會輸出 `Approved by` 與您的使用者名稱，以及 `Worker registered.`。如果顯示的是其他使用者名稱，表示該使用者現在擁有此 Worker。請在該機器上執行 `leapmux daemon worker deregister`，且請勿啟動此 Worker。

代碼的有效期間為 {{< duration registration-code-ttl >}}。如果 Hub 能夠傳送電子郵件，且您的地址已通過驗證，每當有新的 Worker 註冊時，Hub 也會寄信通知您。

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

啟動新的代理程式。在啟動器中，按一下顯示機器名稱的按鈕，然後在 **Worker** 選單中選取新機器。接著選取該機器上的資料夾，輸入訊息，然後按一下 **Send**。

{{% /steps %}}

發生網路故障或重新啟動之後，機器會自動重新連線。

新的機器會從您的另一台機器取得[您的工作空間標題與共享記憶](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。請讓其中一台原有的機器保持在線上，直到 **Preferences → Memory** 將新的機器顯示為 **Up to date**（已是最新狀態）為止。

## 從命令列操作 {#from-the-command-line}

您也可以不使用對話方塊。在新機器上執行上述步驟中的兩個命令，並開啟第一個命令輸出的位址。

接著從您自己的電腦檢查連線，並啟動代理程式。請將資料夾替換為新機器上的儲存庫。如果您有多個工作空間，請加上 `--workspace <title>`。在 Solo 模式中，請省略第一個命令：

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

若要準備多台機器，而不必逐一核准，請參閱[透過指令碼註冊](/docs/self-hosting/managing-workers/#register-from-a-script)。

## 如果發生問題 {#if-something-goes-wrong}

### 註冊失敗時 {#when-registration-fails}

如果第一個命令在輸出結果之前停止，例如在按下 `Ctrl+C` 或網路故障之後，請再次執行。如果 Hub 已經註冊該機器，LeapMux 會完成該次註冊。否則，命令會顯示新的代碼。

| 訊息內容 | 原因 | 處理方式 |
| --- | --- | --- |
| 「no machine waits with this code」（在對話方塊中） | 代碼輸入錯誤，或代碼已過期。 | 檢查代碼，或再次執行命令。 |
| 「A machine at an unknown address asked」（在對話方塊中） | Hub 位於反向代理後方，無法讀取該機器的位址。 | 確認提出要求的時間與您執行命令的時間相符，並且只核准您自己執行的命令。管理員可以修正[代理伺服器的標頭](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)。 |
| 「This LeapMux Hub has no owner yet」 | Hub 還沒有管理員，或在 Solo 模式中還沒有密碼。在設定完成之前，Hub 只會在訊息列出的位址上回應。 | 執行訊息列出的其中一項操作，然後再次執行命令。 |
| 「nobody approved the registration before its code expired」 | 代碼的有效期間為 {{< duration registration-code-ttl >}}。 | 再次執行命令，並核准新的代碼。 |
| 「registration key invalid or already consumed」 | 註冊金鑰僅供指令碼使用，只能使用一次，有效期間為 {{< duration registration-key-ttl >}}。 | 建立新的金鑰，並使用該金鑰執行命令。 |
| 「a pending registration for Hub … exists」 | 先前對另一個 Hub 的註冊嘗試沒有完成。 | 若要捨棄該次註冊，請刪除訊息中顯示的檔案，然後再次執行命令。若要完成該次註冊，請以另一個 Hub 的位址執行命令。 |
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
