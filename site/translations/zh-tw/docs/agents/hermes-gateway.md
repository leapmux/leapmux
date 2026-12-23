---
title: "重新啟動 Hermes 閘道"
description: "重新啟動在 LeapMux 中執行 Hermes 分頁的背景服務：重新啟動會停止哪些項目、應用程式中的操作步驟，以及各種結果的意義。"
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

本頁說明如何從 LeapMux 重新啟動 Hermes 閘道，例如用於載入變更後的設定或新版 Hermes。LeapMux 絕不會自行重新啟動閘道。

Hermes 在單一背景服務（即 Hermes 閘道）中執行所有工作階段。閘道不僅為您的 Hermes 分頁提供服務，也為 LeapMux 之外的 Hermes 聊天、機器人與作業提供服務。因此，重新啟動的對象是整個閘道，而不是單一分頁。關閉 Hermes 分頁時，LeapMux 會停止該工作階段的工作，閘道則會繼續執行。

{{< callout type="warning" >}}
重新啟動會影響閘道所服務的每個 Hermes profile，包括 LeapMux 之外的 profile。重新啟動可能會停止聊天、機器人與作業，相關程式也可能需要重新連線。在 Linux 上，如果先前已結束的 Hermes 閘道仍有命令在執行，重新啟動也可能會停止這些命令。
{{< /callout >}}

## 開始之前 {#before-you-begin}

只有在下列條件全部成立時，LeapMux 才能重新啟動閘道：

- 您在 LeapMux 中擁有該機器，且該機器處於線上狀態。
- 閘道中沒有執行中的工作。
- 閘道以服務方式在您的使用者帳號下執行：在 Linux 上為 systemd 中的 `hermes-gateway.service`，在 macOS 上為 launchd 中的 `ai.hermes.gateway`。

LeapMux 不會重新啟動 Windows 上的閘道。

## 重新啟動閘道 {#restart-the-gateway}

1. 在 Hermes 分頁上按一下滑鼠右鍵，或在側邊欄的 **Workers** 區段中開啟該機器的選單。選取 **Restart Hermes Gateway…**。
2. 選擇機器。Worker 是在機器上執行代理程式的程式。預先選取的 **This Worker** 只會重新啟動這台機器的閘道。**All Workers** 也包含您的其他機器，但僅限具有已連線 Hermes 分頁的機器。
3. 檢視 profile 的數量與警告。開啟 **View Affected Gateways**，即可查看每個 profile，也可以排除其他機器的閘道。
4. 在 60 秒內按一下 **Restart Gateway**。超過這段時間後，請先按一下 **Check Again**。

**Ready** 表示新的閘道正在為相同的 profile 提供服務。檢查您的其他 Hermes 程式，並在需要時重新連線。LeapMux 不會變更該服務的設定。

## 如果發生問題 {#if-something-goes-wrong}

對話方塊可能會在重新啟動開始之前拒絕執行：

- **「Gateway is busy.」（閘道忙碌中）：**\ 閘道中有執行中的工作。等待工作結束，然後按一下 **Check Again**。
- **「A verified Hermes user service is required.」（需要經過驗證的 Hermes 使用者服務）：**\ 閘道並未以服務方式在您的使用者帳號下執行，或 Hermes 使用的不是 `~/.hermes` 資料夾。請改為在終端機中使用 `hermes gateway` 命令重新啟動閘道。
- **「Could not match this tab to the verified service.」（無法將此分頁對應到經過驗證的服務）：**\ 該分頁沒有與此閘道連線。請改從 **Workers** 區段中該機器的選單重新操作。
- **「Could not verify activity.」（無法確認活動狀態）：**\ LeapMux 沒有取得關於閘道的有效回應。檢查機器是否處於線上狀態，以及閘道是否正在執行。然後按一下 **Check Again**。

重新啟動後，每個閘道會顯示下列其中一種結果：

| 結果 | 處理方式 |
| --- | --- |
| **Ready** | 重新啟動成功。 |
| **Busy** | 檢查之後，閘道中開始了新的工作，因此 LeapMux 沒有重新啟動該閘道。請稍後再試。 |
| **Skipped** | 檢查之後，閘道有所變更，或檢查結果已過期。請再執行一次重新啟動。 |
| **Refused** | LeapMux 沒有重新啟動此閘道。結果下方的文字會說明原因。 |
| **Unconfirmed** | 由於連線中斷，或沒有新的閘道及時回應，LeapMux 無法得知結果。請先檢查該機器，因為閘道之後仍可能重新啟動。 |
| **Not attempted** | LeapMux 在出現無法確認的結果後停止，或檢查結果已過期。請針對此閘道再執行一次重新啟動。 |

## 相關頁面 {#related}

- [在 LeapMux 中使用 Hermes](/agents/hermes/)：此代理程式的設定方式、權限與限制。
- [重新啟動、繼續與分叉](/docs/agents/restart-and-fork/)：重新啟動以獨立程式執行的代理程式。
- [您的機器（Worker）](/docs/machines/workers/)：重新啟動機器上的 LeapMux 本身。
