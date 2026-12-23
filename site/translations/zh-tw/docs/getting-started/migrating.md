---
title: "從 tmux 或其他工具移轉"
description: "以 6 個步驟將代理程式、shell 與指令碼從 tmux 移至 LeapMux，查詢日常 tmux 工作的對應做法，並沿用 Orca、Herdr 或 Paseo 的 worktree。"
type: docs
weight: 6
source_blob: 1f21ec0f932f782387b50eb82197ef4a33590000
---

本頁協助您將 `tmux` 中的工作移至 LeapMux，每次移轉一個工作階段。移轉期間可以讓 `tmux` 保持開啟。如果您使用 Orca、Herdr、cmux、T3 Code 或 Paseo，請直接前往[從其他工具移轉](#move-from-another-tool)。

## 開始之前 {#before-you-start}

- 安裝並開啟 LeapMux。如需安裝步驟與視窗各部分的說明，請參閱[快速入門](/docs/getting-started/quick-start/)。
- 確認您有哪些 `tmux` 工作階段。執行 `tmux ls` 即可列出。

下列術語在 LeapMux 中有所不同：

| tmux | LeapMux |
| --- | --- |
| 工作階段（session） | Workspace |
| 視窗（window） | 分頁 |
| 窗格（pane） | Tile，可以包含一個或多個分頁 |
| 伺服器（server） | LeapMux 應用程式或服務，讓代理程式與 shell 持續執行 |

變化最大的是代理程式的呈現方式。在 `tmux` 中，您看到的是代理程式的終端機。在 LeapMux 中，您看到的是聊天，其中包含每次編輯的差異。LeapMux 為 {{< agent-provider-count >}} 種[支援的代理程式](/agents/)提供這種聊天，其他代理程式則和以往一樣在終端機分頁中執行。

## 移轉您的工作 {#move-your-work}

{{% steps %}}

### 建立 workspace {#create-a-workspace}

按 `⌥⌘N` / `Ctrl+Alt+N`，或開啟左側邊欄中 **Workspaces** 旁的 **`⋯`** 選單，然後選取 **New Workspace…**。輸入 `tmux` 工作階段的名稱，然後按一下 **Create**。workspace 開啟時包含一個空的 tile。該 tile 會顯示 launcher，也就是用來開啟分頁的表單。

### 結束 tmux 中的代理程式 {#end-the-agent-in-tmux}

等代理程式完成目前的回合，再於 `tmux` 中結束代理程式。代理程式會將對話保留在磁碟上。請勿同時在兩個程式中執行同一個對話，因為這可能會損毀對話。

### 在 LeapMux 中繼續對話 {#continue-the-conversation-in-leapmux}

1. 在 launcher 中，保持選取 **Agent**。在訊息輸入框下方，選取您在 `tmux` 中使用的代理程式。
2. 按一下訊息輸入框上方的資料夾按鈕，選取您執行代理程式的資料夾，然後按一下 **Use Folder**。
3. 按一下 **Options**。
4. 在 **Resume an existing session** 下方選取您的對話。
5. 輸入訊息，例如 `What did we do last?`，然後按一下 **Send**。

代理程式會根據先前的對話回答。聊天開啟時可能不顯示舊訊息，但代理程式仍記得這些訊息。

### 開啟 shell {#open-your-shells}

在分頁列上按一下 **New Terminal**，選取資料夾，然後按一下 **Open Terminal**。shell 會在新分頁中開啟。請在該分頁中啟動伺服器或記錄檔檢視工具。

### 排列 tile {#arrange-the-tiles}

按一下分頁列右側的 **Split Vertically**，可以將兩個 tile 左右並排；按一下 **Split Horizontally**，則可以上下排列。新的 tile 沒有內容。將分頁拖曳到新 tile 的分頁列，或按一下該 tile 並在其中開啟新分頁。

### 關閉舊的工作階段 {#close-the-old-session}

所有項目都在 LeapMux 中執行之後，請關閉 `tmux` 工作階段。此命令會停止仍在該工作階段中執行的所有程式：

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

分離（detach）之後，`tmux` 伺服器會讓程式繼續執行。若要在 LeapMux 中達到相同效果，請在第一次關閉視窗之前閱讀[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 日常 tmux 工作對照 {#your-daily-tmux-tasks}

`prefix` 是 `tmux` 的前置鍵，預設為 `Ctrl+B`。每個快速鍵都先列出 macOS，再列出 Windows 與 Linux。這些命令要在 LeapMux 的終端機分頁中執行，`leapmux tree` 則會列出每個 workspace、tile 與分頁的 ID。只有一個命令要在 LeapMux 之外、您自己的終端機程式中使用：`leapmux terminal attach` 會在該處顯示 LeapMux 的終端機。

| 工作 | tmux | LeapMux 應用程式 | 命令 |
| --- | --- | --- | --- |
| 建立工作階段 | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| 列出執行中的項目 | `tmux ls` | 左側邊欄 | `leapmux tree` |
| 離開並讓工作繼續執行 | `prefix d` | 先閱讀[哪些項目會繼續執行](/docs/machines/keep-agents-running/)，再關閉視窗 | `Ctrl+]` 可離開 `leapmux terminal attach` |
| 返回 | `tmux attach -t api` | 開啟 LeapMux，然後按一下該 workspace | `leapmux terminal attach <terminal>` |
| 開啟含有 shell 的視窗 | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| 前往下一個視窗 | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| 左右分割 | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| 上下分割 | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| 重新命名視窗 | `prefix ,` | 按兩下分頁 | `leapmux tab rename <tab> <title>` |
| 向上捲動 | `prefix [` | 捲動，或按 `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| 關閉窗格 | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| 暫時開啟 shell | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| 找到需要您處理的窗格 | 視窗上的響鈴標記 | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

網頁瀏覽器會保留其中部分快速鍵供自身使用，例如開啟新分頁的快速鍵。如需所有快速鍵的清單與變更方式，請參閱[鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)。

在 Windows 與 Linux 的終端機分頁中，`Ctrl+]` 會前往下一個分頁，因此無法用來離開 `leapmux terminal attach`。如果在終端機分頁中執行該命令，請加上 `--detach ctrl-b`，之後即可使用 `Ctrl+B` 離開。

`tmux` 的部分功能在 LeapMux 中沒有對應項目：

- LeapMux 沒有前置鍵，也不會讀取 `.tmux.conf`。
- tile 沒有放大（zoom）功能。按 `⇧⌘O` / `Ctrl+Shift+O`，即可在 tile 上層的浮動視窗中顯示分頁。
- 您無法同時在多個終端機中輸入。

## 取代您的指令碼 {#replace-your-scripts}

`tmux` 的指令碼會在窗格中輸入內容、等待一段時間，再讀取畫面。`leapmux` 命令則會自行等待結果。請在 LeapMux 的終端機分頁中執行下列範例，該處可以直接使用此命令。如需在其他終端機中取得此命令的方法，請參閱[使用命令列](/docs/cli/cli-guide/)。適用於 Linux 的 `.AppImage` 套件不包含 `leapmux` 命令，因此還需要[安裝該命令](/docs/getting-started/installation/#install-the-leapmux-command)。

下列 `tmux` 指令碼會在窗格中執行測試，並固定等待 60 秒：

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

以下是在 LeapMux 中完成相同工作的方式。第二個命令會在終端機顯示 `DONE` 時結束；如果 10 分鐘後仍未顯示，命令就會失敗：

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

代理程式不需要終端機。請將 `<agent>` 替換為代理程式分頁的標題或 ID。代理程式完成後，命令會顯示回覆：

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## 從其他工具移轉 {#move-from-another-tool}

Orca、Herdr、cmux、T3 Code 與 Paseo 的 worktree 都是一般的 Git worktree。LeapMux 可以直接在原位置開啟。

{{< callout type="warning" >}}
完成移轉之前，請勿在舊工具中刪除或封存工作。否則 Orca 與 Paseo 會刪除該工作的 worktree，而 Orca 還會刪除分支。
{{< /callout >}}

1. 在儲存庫中執行 `git worktree list`。此命令會顯示每個 worktree 的資料夾。
2. 在舊工具中結束代理程式。
3. 在 LeapMux 中，按一下分頁列上的 **New Agent**，然後選取該 worktree 的資料夾。
4. 按一下 **Options**，然後在 **Resume an existing session** 下方尋找對話。如果代理程式將對話儲存在平常的位置，就會列在該處。否則，請開始新的對話。

各工具的差異如下：

- **Orca：**\ Orca 的一個 workspace 就是一個 worktree。LeapMux 的一個 workspace 則可以包含來自多個 worktree 與儲存庫的分頁。LeapMux 不會執行 `orca.yaml` 中的設定指令碼，因此請讓代理程式安裝相依套件。
- **Herdr：**\ Herdr 的 space 或 workspace 對應 LeapMux 的 workspace，窗格（pane）對應 tile，代理程式則對應聊天。若要保留代理程式的終端機介面，請在終端機分頁中啟動代理程式。
- **cmux：**\ 請先在 cmux 的設定中停用「Clean Up Agent Worktrees」。代理程式完成工作後，此設定會移除其 worktree，而且預設為啟用。在指令碼中，請以 `leapmux agent send --wait` 取代 `cmux chat send`。
- **T3 Code：**\ 一個 thread 對應一個代理程式分頁。LeapMux 不會執行 `t3.json` 中的設定指令碼。
- **Paseo：**\ 一個工作階段（session）對應一個代理程式分頁。LeapMux 不會執行 `paseo.json` 中的設定 hook，也不會複製 `.worktreeinclude` 中列出的檔案。

如需各工具的詳細說明，以及較適合選擇該工具的情況，請參閱[比較](/compare/)頁面。

## 讓代理程式代為移轉 {#let-your-agent-do-it}

將下列提示詞貼到您目前使用的程式開發代理程式：

{{< copy-prompt label="請程式開發代理程式規劃移轉" >}}
請閱讀 https://leapmux.dev/agent-guide.md。接著查看我的 Git 儲存庫、已安裝的程式開發代理程式 CLI，以及我的 tmux 或 worktree 指令碼。請建議合適的 LeapMux 部署方式，協助我安裝，並說明我的每個指令碼改用 leapmux 命令後的寫法。在我同意之前，請勿變更任何內容。
{{< /copy-prompt >}}

## 後續步驟 {#next-steps}

- [平行執行代理程式](/docs/guides/parallel-agents/)：將一項工作分配給多個代理程式與 worktree。
- [透過 SSH 新增機器](/docs/machines/ssh-hosts/)：取代 `ssh` 與遠端的 `tmux` 工作階段。
- [鍵盤快速鍵](/docs/preferences/keyboard-shortcuts/)：學習最常用的快速鍵，並變更其他快速鍵。
