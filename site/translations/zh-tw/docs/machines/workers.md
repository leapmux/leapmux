---
title: "您的機器（Worker）"
description: "了解 Workers 清單：查看哪些機器在線上，重新連線、停止、重新啟動或更新機器，並檢查金鑰已變更的機器。"
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

本頁說明左側邊欄的 **Workers** 區段。此區段會顯示執行代理程式的機器，您也可以從此處控制每台機器。

Worker 是 LeapMux 在機器上執行的元件，負責啟動該機器上的代理程式、終端機與瀏覽器分頁。在 Solo 模式中，LeapMux 會自動在您自己的電腦上啟動一個 Worker。您新增的每台機器各占一列。

## 查看清單 {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="Workers 區段，其中有 4 台機器：ml-train（帶有藍色 CPU 圖示與 SSH 徽章）、gpu-devbox（帶有橘色 Linux 圖示）與 Local（帶有藍綠色 macOS 圖示）顯示綠色圓點，staging-box 則顯示琥珀色圓點、Unknown host key 文字與 Verify Key 按鈕" caption="每一列是一台機器。彩色圖示可在整個應用程式中辨識該機器，圓點表示其狀態。" >}}

- **綠色圓點：**\ 機器在線上。
- **紅色圓點：**\ 機器處於離線狀態。其分頁會顯示最後的內容，但無法使用。
- **琥珀色圓點：**\ 機器需要您處理。名稱下方的文字會說明原因。
- **SSH 徽章：**\ LeapMux [透過 SSH](/docs/machines/ssh-hosts/) 連線至此機器。

每台機器在首次註冊或啟動時，都會取得對應作業系統（Linux、macOS 或 Windows）的圖示，以及目前佈景主題調色盤中的一種顏色。當您有超過一台機器時，LeapMux 會在 checkout、資料夾與分頁上顯示該機器的彩色圖示，方便辨識每個項目所屬的機器。如果工作空間只有一個位置，其所在列會在標題前顯示該圖示。checkout 或資料夾內的分頁不會重複顯示機器圖示，但執行於另一台機器的子分頁除外。

按一下某一列，即可查看連線至該機器的[通道](/docs/machines/tunnels/)。開啟其 `⋯` 選單，或在該列上按一下滑鼠右鍵，即可查看機器的版本、作業系統與所有操作，其中包括 **Check Agents…**（開啟 **Preferences → Agents** 並展開該機器）與 **Automation Runs…**（設定該機器要保留多少次已結束的[自動化執行](/docs/automations/runs/#cleanup-of-old-runs)）。按兩下名稱即可變更名稱。

### 變更機器的圖示與顏色 {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="gpu-devbox 的 Customize Worker 對話方塊，顯示包含範例 checkout 列的即時預覽、13 個佈景主題色塊（已選取橘色）、Random 按鈕、圖示分類分頁、搜尋欄與圖示網格" caption="為機器選取佈景主題顏色與圖示。" >}}

1. 按一下 **Workers** 中的機器圖示，或開啟該機器的 `⋯` 選單並選取 **Change Icon & Color…**。
2. 從佈景主題調色盤中選取顏色，或按一下 **Random** 切換其他顏色。
3. 選取圖示，然後按一下 **Save**。**OS & Devices** 包含 Ubuntu、Debian 與 Fedora 等 Linux 發行版的圖示。**Server & Cloud** 包含 Docker 與 Kubernetes 等平台的圖示。您可以在搜尋欄中搜尋所有類別，包括完整的 Lucide 圖示集。

這項選擇會儲存在該機器上，並在切換佈景主題時自動調整。您也可以在執行 `leapmux daemon worker register` 時傳入 `--icon` 與 `--icon-color`。例如，可以使用 `--icon os:ubuntu`、`--icon platform:docker` 或 `--icon lucide:rocket`。

啟動代理程式、終端機或瀏覽器分頁時，請在啟動器的 **Worker** 選單中選取機器。

## 新增機器 {#add-a-machine}

| 您的情況 | 處理方式 |
| --- | --- |
| 您可以使用 `ssh` 連線至該機器 | 按一下區段標題中的 `>_`。請參閱[透過 SSH 新增機器](/docs/machines/ssh-hosts/)。 |
| 您無法使用 `ssh` 連線至該機器、該機器執行 Windows，或您的電腦關機時仍必須能夠連線至該機器 | 按一下區段標題中的 **+**。請參閱[新增無法透過 SSH 存取的機器](/docs/machines/outbound-worker/)。 |
| 該機器就是這台電腦，且 LeapMux Desktop 已連線至另一台機器上的 Hub | 啟用 **Preferences → Desktop → Run local Worker on this device** |

最後一列的本機 Worker，會在 LeapMux Desktop 開啟且您已登入時執行。當您登出、選取 **Switch Mode…** 或結束應用程式時，其代理程式就會停止。

## 機器離線時 {#when-a-machine-is-offline}

Worker 會自動重新連線。每次失敗後的等待時間會延長，但最多約 4 分鐘。請勿為了加快速度而重新啟動 Worker，因為重新啟動會結束其代理程式與 shell。

名稱下方的文字會說明問題所在：

| 文字 | 說明 | 按鈕 |
| --- | --- | --- |
| **Worker offline** | 機器沒有連線至 Hub | **Refresh Status** 會重新讀取狀態 |
| **Connection interrupted** | 機器在線上，但此視窗與機器的連線已中斷 | **Retry Connection** 會立即連線 |
| **Reconnecting…** | 此電腦的本機 Worker 正在等待下一次嘗試 | **Reconnect** 會立即連線 |
| **Local Worker failed** | 此電腦的本機 Worker 未能啟動 | **Retry Local Worker** 會再次啟動本機 Worker |
| **SSH disconnected** 或 **Sign-in required** | LeapMux 的 SSH 連線已中斷 | 請參閱[重新連線](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | 執行 `ssh` 的電腦不認得此 SSH 機器的金鑰 | **Verify Key** 會顯示金鑰，讓您可以[比對](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | SSH 機器顯示的金鑰與先前不同 | **Verify Key** 會顯示新的金鑰與[處理步驟](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

如果文字顯示閘道已離線，請啟動文字中指出的機器。該機器負責建立至此機器的 [SSH 連線](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

如果機器一直處於離線狀態，請確認機器已開機、處於喚醒狀態，且已連線至網路。接著在該機器上執行 `leapmux daemon worker status`。如需更多原因的說明，請參閱[解決機器與網路問題](/docs/troubleshooting/workers-and-network/)。

## 停止或重新啟動機器 {#stop-or-restart-a-machine}

無論是停止或重新啟動，都會結束該機器在所有工作空間中的每個代理程式、shell、瀏覽器分頁與通道。機器會維持註冊狀態，LeapMux 也會保留對話與每個終端機的最後畫面。如果此機器透過 SSH 連接其他機器，這些連線也會結束，但那些機器上的代理程式會繼續執行。

1. 開啟機器的選單，然後選取 **Restart Worker…** 或 **Stop Worker…**。
2. 開啟 **View Affected Tabs**，並確認沒有重要的工作正在執行。
3. 按一下 **Restart Worker** 或 **Stop Worker**。如果有工作正在執行，重新啟動按鈕會顯示 **Stop Work and Restart**。如果您等待超過 60 秒，請先按一下 **Check Again**，因為清單可能已過時。

重新啟動之後，代理程式會自動再次啟動，並保留對話。因重新啟動而中斷的回合不會繼續。請參閱[停止後會恢復的內容](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)。

停止之後，再次啟動的方式取決於 Worker 的執行方式：

| Worker 的執行方式 | 再次啟動的方式 |
| --- | --- |
| 背景服務 | 在該機器上執行 `leapmux daemon worker start`。下次登入或開機時也會啟動。 |
| 透過 SSH | 在機器的選單中選取 **Connect SSH** 或 **Reconnect SSH** |
| LeapMux Desktop 的本機 Worker | 再次啟用 **Run local Worker on this device** |
| 在終端機中使用 `leapmux daemon worker run` | 再次執行該命令 |

如果某項操作不適用於某台機器，LeapMux 會停用該操作：

- **Solo 模式中您自己的電腦：**\ Worker 是 LeapMux 本身的一部分。請結束並重新開啟 LeapMux Desktop，或執行 `leapmux daemon solo restart`。
- **LeapMux Desktop 的本機 Worker：**\ 只能在該電腦上停止。若要重新啟動該 Worker，請重新啟動 LeapMux Desktop。
- **容器：**\ 您可以重新啟動 Worker，但只有您的容器工具可以停止 Worker。
- **離線的機器，或以系統管理員權限執行的 Worker：**\ 請在該機器上使用命令。

如果對話方塊顯示 **Restart unconfirmed** 或 **Stop unconfirmed**，表示 LeapMux 在得知結果之前就失去連線。請先檢查該機器，再重試。

同一選單中的 **Restart Hermes Gateway…** 控制的是另一項服務。請參閱[重新啟動 Hermes 閘道](/docs/agents/hermes-gateway/)。

## 機器的版本不同時 {#when-a-machine-has-another-version}

機器應執行與 Hub 相同版本的 LeapMux。如果版本不同，部分分頁會無法重新開啟。名稱下方會顯示下列其中一段文字：

- **Update available：**\ LeapMux 可以為您更新此 SSH 機器。請按一下 **Update**。請參閱[更新機器上的 LeapMux](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)。
- **Newer than Hub** 或 **Build mismatch：**\ 按一下 **Details**，即可比較版本並複製命令。

對於背景服務，請在該機器上安裝與 Hub 相同的版本，然後重新啟動該機器上的 Worker。這會結束其代理程式與 shell。如需操作步驟（包括容器的步驟），請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

## 機器的金鑰已變更時 {#when-the-key-of-a-machine-changed}

每個 Worker 都有一把證明其身分的金鑰。LeapMux 會在第一次連線時記住該金鑰。如果之後金鑰不同，LeapMux 不會傳送任何內容至該機器，並會開啟 **Worker public key changed**。

這種情況很少見。Worker 會保留其金鑰，而您重新註冊的機器會視為新機器，不會出現此警告。金鑰不同，可能表示有其他程式冒充您的機器。接受金鑰之前，請先檢查。

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed 對話方塊，顯示預期與宣告的 SHA-256 值及完整公開金鑰，以及 Reject 與 Accept 按鈕" caption="將 Announced 的值與機器本身的值互相比對。" >}}

1. 複製 **Announced** 下方的 **SHA-256** 值，然後按一下 **Reject**。
2. 不透過 LeapMux，在該機器上開啟 shell，例如使用 `ssh`。
3. 顯示 Worker 的狀態：

   ```bash
   leapmux daemon worker status
   ```

4. 將 `Key SHA-256` 這一行與您複製的值互相比對。
5. 如果兩個值相同，請在 **Workers** 中開啟機器的選單，然後選取 **Verify Worker Key…**。在對話方塊中按一下 **Accept**，然後再按一下以確認。
6. 如果兩個值不同，請勿接受金鑰。請通知 Hub 的管理員。

對於下列機器，步驟 3 的命令有所不同：

- **使用 Solo 模式的 LeapMux Desktop 或 `leapmux up` 的電腦：**\ `leapmux daemon solo status`
- **容器中的 Worker：**\ `docker exec <container> leapmux daemon worker status`
- **LeapMux 透過 SSH 連線的機器：**\ 該值是下列輸出最後一行中的 `key_sha256`：

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### 命令拒絕金鑰時 {#when-a-command-refuses-the-key}

`leapmux` 命令與應用程式會各自記住金鑰。拒絕金鑰時，命令會在 `presented` 之後輸出新的值。請以相同的方式比對該值。如果正確，請在命令失敗的電腦上移除舊的金鑰：

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

如果該命令使用了 `--hub`，請在此處傳入相同的 `--hub`。下一次連線會儲存新的金鑰。

Worker 也會記住您其他 Worker 的金鑰。傳送工作空間標題與共享記憶的變更時，以及從分頁建立通道時，都需要這些金鑰。只要某台機器的金鑰與已儲存的金鑰不同，該機器就不會取得任何變更，**Preferences → Memory** 也會指出這一點。檢查新的金鑰之後，請在拒絕該金鑰的機器上移除已儲存的金鑰：

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

若要查看此應用程式或瀏覽器信任的每把金鑰的 SHA-256 值，請開啟 **Preferences → Advanced → Trusted Worker keys**。

## 移除機器 {#remove-a-machine}

選單中的 **Deregister…** 會結束該機器上執行的所有項目，並從 LeapMux 移除該機器。SSH 機器的選單則改為提供 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)。若要再次使用該機器，請重新新增。若要了解該機器磁碟上會保留哪些內容，請參閱[管理 Worker](/docs/self-hosting/managing-workers/#remove-a-worker)。

如果這是您唯一的機器，您也會失去[工作空間標題與共享記憶](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。此時，對話方塊會要求您確認接受這項後果。

## 相關頁面 {#related}

- [哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)：各項操作對代理程式的影響。
- [存取另一台機器上的服務](/docs/machines/tunnels/)：此清單中的通道。
- [信任模型](/docs/security/trust-model/)：LeapMux 為什麼會記住金鑰，以及 Hub 可以看到的內容。
