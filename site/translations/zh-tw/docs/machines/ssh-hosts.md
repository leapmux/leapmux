---
title: "透過 SSH 新增機器"
description: "在可以透過 ssh 連線的 Linux 或 Mac 機器上執行代理程式與終端機。LeapMux 會將自己的程式複製到該機器，因此不需要事先安裝任何軟體。"
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

連接可透過 `ssh` 連線的機器，即可在該機器上執行代理程式與終端機。您不需要事先在該機器上安裝 LeapMux，因為 LeapMux 會將自己的程式複製到該機器。

LeapMux 會使用您自己電腦上的 `ssh` 命令、`~/.ssh/config` 檔案與 SSH 金鑰。之後，代理程式、終端機、檔案與 Git worktree 在該機器上的運作方式，就與在您自己的電腦上相同。您的電腦睡眠時，代理程式仍會在該機器上繼續執行。

{{< video-clip src="remote-workers-ssh" alt="動畫示範：側邊欄中有一個現有的主動向外連線的 Worker，接著開啟 Connect SSH Host，從 SSH 設定中選取一台 Linux 機器，核對其 SHA-256 指紋，觀看 LeapMux 將 Worker 上傳至該機器並啟動，最後在該機器上開啟終端機，執行 uname 與 git status" caption="從 SSH 設定中選取機器、檢查其金鑰，並在該機器上開啟終端機。" >}}

## 開始之前 {#before-you-start}

- LeapMux 正在您的電腦上執行，可以是 Solo 模式的 LeapMux Desktop，或 `leapmux up`。如果採用其他部署方式，請參閱[選擇執行 ssh 的機器](#choose-the-machine-that-runs-ssh)。
- `ssh <machine>` 可以在您電腦的終端機中使用。也可以使用 `~/.ssh/config` 中的跳板主機。
- 該機器執行 Linux（`amd64` 或 `arm64`）或 Apple 晶片上的 macOS。如果是 Windows，或無法使用 `ssh` 連線的機器，請參閱[新增無法透過 SSH 存取的機器](/docs/machines/outbound-worker/)。
- 該機器已安裝您的程式開發代理程式，例如 `claude` 或 `codex`，且您已在該機器上登入該代理程式。

## 連接機器 {#connect-the-machine}

{{% steps %}}

### 開啟表單 {#open-the-form}

在左側邊欄的 **Workers** 區段中，按一下 `>_`（**Connect SSH Host**）。

### 選擇機器 {#choose-the-machine}

按一下 **From ~/.ssh/config** 下方的名稱。如果清單中沒有該機器，請在 **SSH host** 中輸入，例如 `gpu-box`、`alice@10.0.0.42` 或 `alice@10.0.0.42:2222`。

### 測試連線 {#test-the-connection}

按一下 **Test Connection**。LeapMux 會顯示該機器的作業系統，以及找到的程式開發代理程式。

{{< screenshot src="ssh-host-dialog" alt="Connect SSH Host 對話方塊，包含 SSH 設定中的兩台機器、已選取的機器 ml-train，以及綠色的測試結果，其中顯示 linux amd64 與偵測到的代理程式 agy、claude 與 codex" caption="測試會顯示作業系統與 LeapMux 找到的代理程式。" >}}

### 檢查機器的金鑰 {#check-the-key-of-the-machine}

如果您的電腦從未連線至此機器，**Verify SSH Host Key** 就會開啟。請將指紋與伺服器管理員或雲端主控台提供的指紋互相比對。如果相同，請按一下 **Trust & Test**。如果不同，請按一下 **Cancel**，因為可能是另一台伺服器代替您的伺服器回應。LeapMux 會將受信任的金鑰新增至您電腦的 `known_hosts` 檔案。

### 連線 {#connect}

按一下 **Save & Connect**。LeapMux 可能會先要求您[證明身分](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。接著，LeapMux 會將自己的程式複製到該機器並啟動。該機器會顯示在 **Workers** 中，並帶有綠色圓點與 **SSH** 徽章。

### 在該機器上開啟代理程式 {#open-an-agent-there}

啟動新的代理程式或終端機。在啟動器中，按一下顯示機器名稱的按鈕，然後在 **Worker** 選單中選取新機器。接著選取該機器上的資料夾。

{{% /steps %}}

**Save** 會儲存機器，但不會連線。該機器隨即會顯示在 **Workers** 中，在此處按一下即可連線。

## 密碼、密碼片語與安全金鑰 {#passwords-passphrases-and-security-keys}

當 SSH 需要密碼、密碼片語（passphrase）、一次性代碼，或觸碰安全金鑰時，LeapMux Desktop 會詢問您。此功能需要您的電腦安裝 OpenSSH 8.5 或更新版本。您可以選擇 LeapMux 保留密碼或密碼片語的時間：

- **Use once：**\ LeapMux 會立即清除。
- 密碼片語的 **Until LeapMux quits**，或密碼的 **This session**：LeapMux 會保留在記憶體中。根據預設，LeapMux 會在 12 小時後清除，或在 4 小時未使用後清除。
- **作業系統的密碼儲存區**，例如 macOS 鑰匙圈（Keychain）：LeapMux 會一直保留，直到您刪除為止。若要刪除密碼，請在機器的選單中選取 **Forget Saved Password**。此操作不會刪除已儲存的密碼片語。若要刪除密碼片語，請開啟密碼儲存區，並移除 `LeapMux SSH Credentials` 中帳號以 `key-v1` 開頭的項目。

LeapMux 絕不會提示您儲存一次性代碼或 PIN。若要變更這兩個時間，或停用這些詢問，請開啟 [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked)。

使用 `leapmux up` 或 `leapmux` 命令時，LeapMux 一律不會詢問。此時您需要一把無需互動即可使用的金鑰，例如透過 `ssh-agent`。下列命令必須在執行 `ssh` 的電腦上成功：

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux 也會使用您系統或密碼管理工具的 SSH agent。若要了解 LeapMux 如何保護這些機密資訊，請參閱[信任模型](/docs/security/trust-model/)。

## 重新連線 {#reconnect}

睡眠或網路故障之後，LeapMux 會自動重新連線。每次失敗後的等待時間會延長，但絕不會比 1 分鐘長太多。若要立即嘗試，請按一下機器名稱下方的 **Retry Now** 或 **Reconnect**。

- **Sign-in required：**\ 自動嘗試連線時，絕不會要求輸入密碼。請按一下 **Sign In**。
- **機器已重新啟動：**\ LeapMux 會重新連線，並在該機器上啟動自己的程式。代理程式會重新啟動並保留對話，但[因重新啟動而中斷的回合不會繼續](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)。如果機器仍顯示綠色圓點但沒有回應，請在其選單中選取 **Reconnect SSH**。
- **您電腦上的 LeapMux 已重新啟動：**\ 按一下 **Reconnect**。若要在每次啟動 LeapMux 後連接該機器，請在其[進階選項](/docs/machines/ssh-options/#advanced-options)中啟用 **Auto-connect when LeapMux starts**。

## 中斷連線、停止或移除 {#disconnect-stop-or-remove}

在機器的選單中選取操作：

| 操作 | 該機器上的代理程式與終端機 | LeapMux 中的機器 |
| --- | --- | --- |
| **Disconnect SSH** | 繼續執行 | 保留，但處於離線狀態。使用 [**Direct** 傳輸方式](/docs/machines/ssh-options/#transport)時，機器仍會在線上。 |
| **Restart Worker…** | 停止，之後代理程式會重新啟動 | 保留 |
| **Stop Worker…** | 停止 | 保留。只有在您選擇重新連線時，LeapMux 才會再次連線。 |
| **Remove SSH Host…** | 停止 | 移除 |

{{< callout type="warning" >}}
**Remove SSH Host…** 會結束已連線機器上的代理程式與終端機。若要保留這些代理程式與終端機，請在對話方塊中取消勾選 **Deregister linked LeapMux Worker**。如果機器未連線，其代理程式會在您看不到的地方繼續執行。若要結束這些代理程式，請勾選 **Stop remote Worker daemon**。

如果這是您唯一的機器，移除後也會失去[您的工作空間標題與共享記憶](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。
{{< /callout >}}

## 更新機器上的 LeapMux {#update-leapmux-on-the-machine}

當 LeapMux 可以在該機器上安裝較新的版本時，會顯示 **Update available**。更新會結束該機器上的代理程式與 shell，代理程式會在更新後重新啟動。

1. 按一下機器名稱下方的 **Update**。
2. 讓 **Refresh remote LeapMux binary before restarting** 保持勾選。
3. 比較版本，然後按一下 **Update & Restart**。如果有工作正在執行，按鈕會顯示 **Stop Work, Update and Restart**。

如果按鈕顯示 **Downgrade & Restart**，表示您將安裝的版本比該機器目前的版本舊。對於某些開發版本，LeapMux 無法判斷哪個版本較舊。此時對話方塊會警告您。

## 選擇執行 `ssh` 的機器 {#choose-the-machine-that-runs-ssh}

網頁瀏覽器無法執行 `ssh`，Hub 也絕不會執行此命令，而是由 Worker 為您執行。LeapMux 將此 Worker 稱為 SSH 閘道。閘道需要 SSH 金鑰，而且在您使用遠端機器期間必須處於線上狀態。

| 使用 LeapMux 的方式 | 執行 `ssh` 的位置 |
| --- | --- |
| Solo 模式的 LeapMux Desktop，或 `leapmux up` | 您的電腦。不需要進行任何操作。 |
| 連線至另一台機器上的 Hub 的 LeapMux Desktop | 您的電腦，但必須先在 **Connect SSH Host** 中按一下 **Run Local Worker on This Device** |
| 連線至另一台機器上的 Hub 的網頁瀏覽器 | 具有您的 SSH 金鑰的[另一個 Worker](/docs/machines/outbound-worker/) |

如果有多個 Worker 可以執行 `ssh`，請在 **Connect via Worker** 中選取一個。之後，**Workers** 清單會在每台 SSH 機器下方顯示 `via <gateway>`。

如果您沒有其他 Worker，請在您的電腦上使用 `leapmux` 命令。該機器會保持連線，直到您按 `Ctrl+C` 為止：

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## 從命令列操作 {#from-the-command-line}

下列命令可以完成相同的工作。請在 LeapMux 以外的終端機中執行。在 LeapMux 的分頁中，只能使用 `leapmux ssh list` 與 `leapmux ssh get`。

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

若要在該機器上執行單一命令，請在命令中加上 `--ssh <host>`。請參閱[在另一台機器上執行命令](/docs/cli/remote-commands/)。

## 如果發生問題 {#if-something-goes-wrong}

### SSH host key changed（SSH 主機金鑰已變更） {#ssh-host-key-changed}

該機器顯示的金鑰與先前不同。可能是有人重建了伺服器，或是另一台伺服器代替該機器回應。LeapMux 會拒絕連線，而且沒有任何按鈕可以略過此檢查。

1. 將 **Presented** 下方的指紋，與伺服器管理員或雲端主控台提供的指紋互相比對。
2. 如果相同，請在執行 `ssh` 的電腦上，執行對話方塊中的 `ssh-keygen -R` 命令。
3. 重新連線，並檢查新的金鑰。

### 信任金鑰的按鈕已停用 {#the-button-to-trust-the-key-is-disabled}

該按鈕顯示為 **Trust & Test** 或 **Trust & Connect**。跳板主機的金鑰未知時，按鈕會停用，因為 LeapMux 只能新增最後一台機器的金鑰。請在執行 `ssh` 的電腦上，於終端機中執行一次 `ssh <jump-host>`，並接受金鑰。

### 機器無法執行程式 {#the-machine-cannot-run-the-program}

部分機器會使用掛載選項 `noexec`，封鎖家目錄中的程式。請在[進階選項](/docs/machines/ssh-options/#advanced-options)的 **Remote dir** 中選擇其他資料夾。您也可以自行在該機器上安裝 `leapmux`，並在第一次連線之前，將[程式來源](/docs/machines/ssh-options/#binary-source)設為 **Existing**。

### Reset SSH Worker registration?（重設 SSH Worker 註冊？） {#reset-ssh-worker-registration}

LeapMux 已連線至該機器，但 Hub 不再認得該機器。例如，從舊備份還原 Hub 之後就會發生這種情況。

重設會結束該機器上的代理程式與 shell、刪除其舊的註冊資訊，然後重新註冊。請先確認對話方塊顯示的是正確的機器，且您使用的是正確的 Hub。接著按一下 **Reset Registration** 並確認。如果您不確定，請按一下 **Cancel**。

如需更多錯誤的說明，請參閱[解決機器與網路問題](/docs/troubleshooting/workers-and-network/)。

## 相關頁面 {#related}

- [SSH 選項與主機金鑰](/docs/machines/ssh-options/)：其他連接埠、金鑰或資料夾，以及機器連線至 LeapMux 的方式。
- [您的機器（Worker）](/docs/machines/workers/)：機器的圓點與選單所代表的意義。
- [存取另一台機器上的服務](/docs/machines/tunnels/)：開啟此機器的資料庫或開發伺服器。
- [SSH 命令](/docs/reference/commands/workers-and-events/#leapmux-ssh)：`leapmux ssh` 的所有旗標。
