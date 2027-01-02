---
title: "終端機"
description: "在分頁中開啟 shell、使用單一快速鍵在分頁上方顯示 Quake 終端機、重新啟動已結束的 shell，以及選擇 LeapMux 提供的 shell。"
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

終端機分頁會在與代理程式相同的機器上執行 shell。本頁說明如何開啟終端機、如何使用單一快速鍵在分頁上方顯示 shell，以及 shell 結束時會發生什麼情況。

shell 會讀取您的 shell 設定檔，因此具有您熟悉的提示字元、別名與 `PATH`。`vim`、`htop` 與 `tmux` 等使用整個畫面的程式也能正常運作。

## 開啟終端機 {#open-a-terminal}

1. 按一下[分頁列](/docs/workspace/open-a-tab/)中的 **New Terminal**，或按 `⌘T` / `Ctrl+T`。啟動器隨即開啟。
2. 檢查資料夾，並視需要變更。啟動器一開始會使用[目前分頁的資料夾](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。
3. 輸入第一個命令，或將輸入框留空。
4. 按 `Enter`，或按一下 **Open Terminal** 或 **Run in Terminal**。

終端機會在啟動器的位置開啟。如果您輸入了命令，shell 會在讀取您的 shell 設定檔後執行該命令。命令結束後，shell 會保持開啟。

{{< screenshot src="new-terminal-dialog" alt="終端機的啟動器，包含用於 Worker、shell、資料夾、Scratch、Git 模式與 Options 的按鈕，以及命令 git status -sb、Keep Draft 核取方塊與 Run in Terminal 按鈕" caption="在第一個命令的輸入框上方，檢查 shell 與資料夾。" >}}

輸入框上方的按鈕有下列用途：

| 按鈕 | 用途 |
| --- | --- |
| Worker | 執行 shell 的機器 |
| Shell | 其他 shell，例如 `bash` |
| 資料夾 | Shell 啟動時所在的資料夾 |
| **Scratch** | 供 shell 使用的[全新空白資料夾](/docs/agents/start-an-agent/#work-without-a-project) |
| Git 模式 | 其他分支或 [worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | 標題，或[子分頁](/docs/workspace/open-a-tab/#open-a-child-tab)的父分頁 |

按 `Shift+Enter` 可撰寫多行命令。選取 **Keep Draft**，即可在背景開啟終端機，並讓表單保持開啟，以便開啟下一個終端機。

若要直接開啟 shell 而不使用表單，請開啟分頁列的箭頭選單，然後在 **Terminals** 下選擇 shell。該 shell 同樣會在目前分頁的資料夾中啟動。

## Quake 終端機 {#quake-terminal}

Quake 終端機是位於面板中的 shell，該面板會滑出並覆蓋在分頁上方。若要執行 `git status` 等簡短的命令，您可以使用 Quake 終端機，而不必開啟新分頁。此名稱源自遊戲 Quake 的主控台。

1. 選取分頁。shell 會在此分頁的資料夾中啟動。
2. 按 ``⌃` `` / ``Ctrl+` ``。使用 `Esc` 下方的按鍵；在 Mac 上，使用 Control 鍵，而不是 Command 鍵。面板隨即開啟。
3. 再次按相同的按鍵，即可隱藏面板。

{{< screenshot src="quake-terminal" alt="透明的終端機面板，覆蓋 3 個 tile 的上半部，並顯示 git diff --stat 的輸出" caption="使用 Quake 終端機時，面板會覆蓋部分 tile。" >}}

每個資料夾都有自己的 Quake 終端機。在同一個資料夾中工作的所有分頁，會在您的所有裝置上顯示相同的 shell。使用按鍵時，只有您目前使用的裝置會顯示或隱藏面板。`leapmux terminal quake open`、`close` 與 `toggle` 命令則會作用於每個已開啟、且有分頁位於該資料夾中的 LeapMux 視窗。

面板隱藏時，shell 仍會執行。當您輸入 `exit`，或者關閉或封存最後一個使用該資料夾的分頁時，shell 就會結束。下次按下按鍵時，會啟動新的 shell。

您可以在 **Preferences → Terminal** 中設定面板的位置、大小與速度。

## 複製、貼上與捲動 {#copy-paste-and-scroll}

- **複製：**\ 選取文字。LeapMux 會立即複製該文字。
- **貼上：**\ 按 `⌘V` / `Ctrl+Shift+V`。
- **捲動：**\ 使用滑鼠滾輪，或按 `⌥PageUp` 與 `⌥PageDown` / `Alt+PageUp` 與 `Alt+PageDown`。終端機會保留最後 1,000 行。
- **重新命名分頁：**\ 按兩下分頁的名稱。程式設定視窗標題時，只有分頁的工具提示會顯示該標題。
- **字型與色彩：**\ 在 **Preferences → Terminal** 中設定文字大小與背景，並在 **Preferences → Appearance** 中設定色彩佈景主題。

使用滑鼠選取文字時，選取內容旁會開啟小型工具列：

- **Quote** 與 **Paste into Chat** 會將文字以程式碼區塊的形式加入您要傳送給代理程式的訊息草稿。
- **Comment** 會針對該文字撰寫[評論草稿](/docs/guides/review-a-change/)。您可以將這則評論與其他評論一起傳送。
- **Ask in Side Chat…** 會在[側邊聊天](/docs/agents/side-chats/)中針對該文字提問。

{{< screenshot src="terminal-selection" alt="終端機分頁，顯示一個失敗測試的輸出。其中一行已選取，旁邊的小型工具列有五個按鈕，最後一個是 Ask in Side Chat。" >}}

此工具列需要使用滑鼠，因為終端機不支援以手指選取文字。有些程式（例如 `vim`）可以自行讀取滑鼠操作。在 Windows 與 Linux 上，按住 `Shift` 即可在這類程式中選取文字。在 macOS 上，程式讀取滑鼠操作時，無法選取文字。

{{< screenshot src="terminal-pane" alt="以彩色顯示 git status 與 go test 輸出的終端機分頁" caption="檔案差異旁邊的終端機分頁" >}}

終端機分頁上的圓點，表示在您查看其他分頁時發生了下列其中一種情況：

- 程式發出響鈴或傳送通知。
- shell 已結束。
- shell 未能啟動。

## Shell 結束時 {#when-the-shell-ends}

當您關閉瀏覽器、切換到其他工作空間，或連線中斷時，shell 會繼續執行。您返回時，LeapMux 會顯示目前的畫面。如需會結束 shell 的事件（例如 Worker 重新啟動）的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

shell 結束後，分頁會保持開啟，並顯示最後的輸出與結束代碼。分頁的名稱會加上刪除線。

- 按 `Enter`，即可在相同的資料夾中啟動新的 shell。LeapMux 會在上方保留先前的輸出，且不會再次執行第一個命令。
- 按 `Ctrl+D`，即可關閉分頁。

關閉終端機分頁時，LeapMux 會停止 shell 及其啟動的所有程式。如果仍有程式在執行，LeapMux 會[先詢問您](/docs/workspace/tabs/#close-a-tab)。

## 在終端機中使用 leapmux 命令 {#use-the-leapmux-command-in-a-terminal}

使用 `leapmux` 命令，即可從 shell 控制您的工作空間。每個終端機都提供此命令，並具備專屬的登入資訊，但 LeapMux Desktop 的 `.AppImage` 版本除外。使用該版本時，請先[安裝此命令](/docs/getting-started/installation/#install-the-leapmux-command)。例如，下列命令會顯示分頁的狀態：

```sh
leapmux tab get
```

Quake 終端機屬於資料夾，而不屬於分頁。因此，`leapmux tab get` 等命令在 Quake 終端機中需要指定目標。請參閱[分頁內的命令](/docs/cli/inside-a-tab/)。

若要透過指令碼開啟終端機、在其中執行命令並讀取其輸出，請參閱[等待代理程式、終端機與事件](/docs/cli/waits-and-events/)與[終端機命令](/docs/reference/commands/terminals/)。

## 選擇 LeapMux 提供的 shell {#choose-the-shells-that-leapmux-offers}

[Worker](/docs/machines/workers/) 是執行終端機的程式，會在啟動時尋找 shell。Worker 會先提供您的預設 shell，再提供在其 `PATH` 中找到的下列 shell：`sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh` 與 `powershell`。

預設 shell 是下列項目中第一個存在的項目：

1. `LEAPMUX_DEFAULT_SHELL` 的值
2. `SHELL` 的值
3. 您的作業系統帳號的登入 shell，在 Windows 上則為 PowerShell

若要提供其他清單，請在 Worker 的環境中設定 `LEAPMUX_SHELLS`。使用 `:` 分隔各個 shell，在 Windows 上則使用 `;`。每個 shell 都以名稱或完整路徑表示。例如，使用 `LEAPMUX_SHELLS=/bin/bash:fish` 時，Worker 會提供預設 shell、`/bin/bash` 與 `fish`。

Worker 只會在啟動時讀取這些變數。以服務方式執行的 Worker 看不到您 shell 中的變數。如需為 Worker 提供變數的說明，請參閱[以服務方式執行](/docs/self-hosting/services/)。

## 如果發生問題 {#if-something-goes-wrong}

### 清單中缺少某個 shell {#a-shell-is-missing-from-the-list}

Worker 只會在啟動時尋找 shell，且只會在自己的 `PATH` 中尋找。在 Worker 下次啟動之前，您可以開啟終端機，並輸入新 shell 的名稱。若要讓 Worker 立即再次尋找，請[重新啟動 Worker](/docs/machines/workers/)。重新啟動會結束該機器上的所有 shell 與所有執行中的回合，因此請等到這些工作完成後再重新啟動。

### Quake 終端機的按鍵沒有反應 {#the-key-for-the-quake-terminal-does-nothing}

在日文鍵盤上，此按鍵可能會切換輸入法。請在 **Preferences → Keyboard Shortcuts** 中，為 **Toggle Quake Terminal** 選擇其他按鍵。

### 分頁的名稱變淡 {#the-name-of-the-tab-is-faded}

機器已離線，或您的裝置已中斷連線。shell 可能仍在執行。連線恢復後，LeapMux 會再次顯示其輸出。

## 相關頁面 {#related}

- [啟動代理程式](/docs/agents/start-an-agent/)：如何選擇資料夾，以及啟動器的其他欄位。
- [鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)：可在終端機中使用的所有按鍵。
- [偏好設定](/docs/preferences/settings/)：字型、色彩與 Quake 終端機。
