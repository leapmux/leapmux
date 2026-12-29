---
title: "解決代理程式與終端機問題"
description: "解決代理程式未列出、無法啟動或沒有回應，終端機已結束，缺少 shell，以及分頁中出現「no Hub selected」錯誤等問題。"
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

如果代理程式或終端機無法啟動、沒有回應，或行為與在您自己的 shell 中不同，請參閱本頁。請在執行該代理程式的機器上進行所有檢查。最快的方式是使用該機器上的 LeapMux 終端機分頁，但步驟要求使用您自己的終端機時除外。

## 代理程式未出現在啟動器中 {#my-agent-does-not-appear-in-the-launcher}

代理程式與模型的選單顯示 **No agents available**，或未列出您已安裝的代理程式。如果選單顯示 **Agents unavailable**，表示 LeapMux 無法查詢該機器。請確認機器在線上。

只有在機器的登入 shell 找得到某個代理程式的命令時，LeapMux 才會列出該代理程式。在 Windows 上，此 shell 預設為 PowerShell，因此 LeapMux 找不到只安裝在 WSL 中的代理程式。請將這類代理程式也安裝在 Windows 中。如需每個代理程式的命令，請參閱[代理程式功能矩陣](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for)。

1. 開啟 **Preferences → Agents**（或在 **Workers** 中開啟該機器的選單並選取 **Check Agents…**），並展開該機器，即可查看其登入 shell、`PATH`、找到的執行檔與提示。若使用命令列，請執行 `leapmux doctor --provider <provider>`（或 `leapmux doctor --provider all`）。
2. 在啟動器中，查看訊息輸入框上方的第一個按鈕。該按鈕必須顯示您安裝代理程式的機器。
3. 在該機器上開啟終端機分頁，並執行代理程式的命令，例如 `claude --version`。
4. 如果 shell 找不到該命令，請在該機器上安裝代理程式。如果已安裝代理程式，請在 shell 設定檔（例如 `~/.zshrc` 或 `~/.bashrc`）中，將代理程式所在的目錄加入 `PATH`。
5. 在啟動器中，開啟代理程式與模型的選單，然後按一下 **Refresh Agents and Models**。

選單現在會列出該代理程式。`leapmux agent providers` 會輸出相同的清單。

如果仍未列出，請檢查下列原因：

- **別名或包裝程式（wrapper）：**\ 別名、函式或指令碼可以代替該命令，但必須在前景執行代理程式、傳遞所有引數、將標準輸入與標準輸出留給代理程式，並傳回代理程式的結束代碼。
- **Windows 上的命令提示字元（Command Prompt）：**\ LeapMux 無法透過命令提示字元啟動代理程式。如果您已將 `LEAPMUX_DEFAULT_SHELL` 設為命令提示字元，請針對執行 LeapMux 的處理程序移除該變數，或將其設為 PowerShell。
- **不常見的 shell：**\ LeapMux 會讀取 Bash、Zsh、Fish、POSIX sh、Dash、BusyBox ash、posh、Ksh 93、mksh、Csh、Tcsh、Elvish、Nushell、Xonsh、Yash、Windows PowerShell 5.1 與 PowerShell 7 的設定檔。如果使用 Nushell，請使用近期的發行版本。
- **未使用登入 shell：**\ `use_login_shell` 選項預設為啟用。停用時，LeapMux 不會讀取登入 shell 的設定檔。如需此選項的說明，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。
- **ZCode：**\ LeapMux 也會尋找 ZCode 桌面應用程式。如需設定其他位置的說明，請參閱[在 LeapMux 中使用 ZCode](/agents/zcode/)。

## 代理程式無法啟動 {#the-agent-fails-to-start}

分頁會顯示 **Claude Code failed to start** 之類的訊息，並在下方顯示錯誤。

1. 開啟 **Preferences → Agents**（或在 **Workers** 中開啟該機器的選單並選取 **Check Agents…**），或從命令列執行 `leapmux doctor --provider <provider>`，即可查看就緒狀態、登入狀態、錯誤訊息與提示。
2. 查看錯誤訊息。在大多數情況下，錯誤來自代理程式本身。
3. 在同一台機器上的同一個資料夾中開啟終端機分頁，並在其中啟動代理程式，例如執行 `claude`。
4. 修正代理程式回報的問題。常見的原因是登入資訊已過期，或資料夾已不存在。
5. 返回代理程式的分頁，然後選擇錯誤下方的 **Restart Agent…**。

分頁會保留聊天內容與設定。如需代理程式無法繼續對話時的處理方式，請參閱[重新啟動、繼續與分叉](/docs/agents/restart-and-fork/)。

如果 Worker 回報所選的 Git worktree 已變更，請保留您的檔案。檢查 checkout 的路徑與您選取的分支。Worker 會檢查該 worktree 的 Git 管理目錄中的 `leapmux/worktree-id`。如果檔案遺失或內容已變更，Worker 會拒絕重新啟動分頁。確認 checkout 無誤後，在新分頁中開啟該 checkout。

如果 Scratch 資料夾從清單中消失，請保留原本的資料夾。標記檔遺失或變更時，Worker 就無法驗證該資料夾。建立[新的 Scratch 資料夾](/docs/agents/start-an-agent/#work-without-a-project)。複製您的檔案，包括需要的計畫與上傳的檔案，但請勿覆寫新資料夾中的 `.leapmux/scratch-token`。只清除 `.leapmux/tmp` 就能保留權杖（token）。

如果缺少 [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker)，已註冊的 Scratch 資料夾可能不會出現在清單中。光憑清單是空的，無法判斷是否曾註冊過資料夾。

只有在確定 Worker 初次建立 Scratch 資料夾時尚未寫入標記檔就已停止，且後續也從未成功建立 Scratch 資料夾時，才可以將基底目錄移到別處。停止 Worker。將整個 `scratch` 目錄移到別處，並保留其中的所有內容。啟動 Worker，然後再次建立 Scratch 資料夾。

### 啟動時間超過 5 分鐘 {#the-start-takes-longer-than-five-minutes}

如果代理程式在 5 分鐘後仍未就緒，LeapMux 就會停止該代理程式。如果機器速度較慢，請延長等待時間。新的限制會在重新啟動後生效，而**重新啟動會結束該機器上的所有 shell 與所有代理程式的回合**。

如果使用 LeapMux Desktop 或 `leapmux up`，請開啟 **Preferences → Administration → Limits & Timeouts**，並將 **Agent startup timeout** 設為 `600` 秒。接著重新啟動 LeapMux。

如果 Worker 以獨立的服務執行，請在該 Worker 的機器上，使用您自己的終端機執行下列命令：

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## 傳送給 ZCode 的第一則訊息失敗 {#the-first-message-to-zcode-fails}

ZCode 回報未設定模型提供者，或回報 LeapMux 沒有認證資訊。這表示在此機器上，ZCode 沒有可供 LeapMux 使用的登入資訊。

1. 在執行代理程式的機器上，開啟 ZCode 桌面應用程式。
2. 登入，並在其中傳送一則訊息。
3. 在 LeapMux 中，選擇分頁選單中的 **Restart Agent…**。

## 命令或 API 金鑰在終端機中可以使用，但在代理程式中無法使用 {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux 會透過您的登入 shell 啟動每個代理程式，因此代理程式會取得 shell 設定檔中的變數。如果變數只在某個終端機視窗中設定，代理程式就不會取得該變數。

1. 將變數加入 shell 設定檔，例如在 `~/.zshrc` 中加入 `export MY_API_KEY=...`。
2. 在 LeapMux 中開啟新的終端機分頁，並執行 `printenv MY_API_KEY`。shell 會輸出該變數的值。
3. 選擇代理程式分頁選單中的 **Restart Agent…**。新的處理程序會重新讀取設定檔。

## 訊息一直等待，代理程式沒有任何動作 {#my-message-waits-and-the-agent-does-nothing}

請查看 composer 上方。該處會顯示下列其中一個原因：

- **有尚待回應的核准要求或提問。**\ 代理程式正在等待您的回答。回合結束後，才會送出下一則訊息。
- **Queue paused because the agent was interrupted.**（代理程式遭到中斷，因此佇列已暫停。）您或其他代理程式中斷了該代理程式，而每次中斷後，LeapMux 都會暫停佇列。按一下 **Resume**，即可傳送等待中的訊息。
- **Queue paused because LeapMux restarted while the agent worked.**（LeapMux 在代理程式工作時重新啟動，因此佇列已暫停。）代理程式不會重複執行因重新啟動而結束的回合。按一下 **Resume**，然後傳送訊息，例如「Continue where you stopped」（從停止的地方繼續）。
- **Queue paused because the agent stopped.**（代理程式已停止，因此佇列已暫停。）查看聊天中的錯誤，重新啟動代理程式，然後按一下 **Resume**。
- **Queue paused because an input may not have reached the agent.**（某則輸入可能沒有送達代理程式，因此佇列已暫停。）重試可能會將訊息傳送第二次，因此請先閱讀聊天中的最後幾則訊息，再按一下 **Retry**。

如需佇列各種狀態的說明，請參閱[訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)。

## 變更設定後，代理程式重新啟動 {#the-agent-restarts-after-i-change-a-setting}

這是正常現象。大多數設定會套用至執行中的代理程式，但每個代理程式都有少數設定需要新的處理程序。此時 LeapMux 會在同一個分頁中重新啟動代理程式，對話也會繼續。如果新的處理程序未啟動，請參閱[代理程式無法啟動](#the-agent-fails-to-start)。

## 無法從聊天中複製圖片 {#i-cannot-copy-an-image-from-the-chat}

透過 HTTPS 或在 localhost 上存取 LeapMux。允許瀏覽器將資料寫入剪貼簿。如果瀏覽器無法複製圖片，請按一下 **Download Image**。如果下載失敗，請確認瀏覽器允許下載，且儲存位置有足夠的可用空間。

## 終端機不接受輸入，並顯示「Press Enter to restart」 {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

終端機的最後一行是下列其中之一：

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

第一行表示 shell 已結束，例如在執行 `exit` 之後。第二行表示該機器上的 LeapMux 已停止或重新啟動。舊的輸出會保留在畫面上。

按 **Enter** 可在同一個目錄中啟動新的 shell。按 `Ctrl+D` 可關閉分頁。

## shell 未出現在啟動器中 {#my-shell-does-not-appear-in-the-launcher}

啟動器未列出您已安裝的 shell，或顯示 **No shells available**。

LeapMux 會在 `PATH` 中尋找 `sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh` 與 `powershell`，並加入您的預設 shell。LeapMux 只會尋找一次，並保留結果直到重新啟動為止。

- **剛安裝的 shell：**\ 重新啟動該機器上的 LeapMux。這會結束該機器上執行中的 shell 與代理程式的回合。
- **其他 shell：**\ 在執行 LeapMux 的處理程序環境中，將 `LEAPMUX_DEFAULT_SHELL` 設為該 shell 的名稱或路徑。
- **您自己的清單：**\ 在相同的環境中設定 `LEAPMUX_SHELLS`。LeapMux 便會提供此清單中的 shell 與您的預設 shell。各項目的分隔方式與 `PATH` 相同。

## `leapmux` 顯示「no Hub selected」 {#leapmux-says-no-hub-selected}

命令會輸出下列錯誤：

```text
error: not_logged_in: no Hub selected
```

**在 LeapMux 的分頁中**，命令會從 `LEAPMUX_CONTROL_SOCK` 與 `LEAPMUX_CONTROL_TOKEN` 這兩個變數取得連線。此錯誤表示缺少這些變數。

1. 執行 `env | grep LEAPMUX_CONTROL`。如果變數存在，此命令會輸出數行內容。
2. 如果沒有輸出任何內容，表示這些變數已由指令碼或巢狀 shell 移除。開啟新的終端機分頁，並在其中執行命令。
3. 如果新分頁中也沒有這些變數，表示 LeapMux 無法為其分頁建立連線。如需該機器記錄檔的位置，請參閱[疑難排解](/docs/troubleshooting/)。記錄檔會說明原因。在 macOS 與 Linux 上，常見的原因是資料目錄的權限，或路徑過長。

**在您自己的終端機中**，登入一次：

```sh
leapmux auth login --hub https://hub.example.com
```

請將位址取代為您在瀏覽器中開啟的位址。在沒有瀏覽器的機器上，請加上 `--device-code`。如需詳細資訊，請參閱[使用命令列](/docs/cli/cli-guide/)。

## 相關頁面 {#related}

- [支援的代理程式](/agents/)：每個代理程式的設定步驟與限制。
- [權限與核准](/docs/agents/permissions/)：代理程式要求核准或不要求核准的原因。
- [哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)：電腦重新啟動或睡眠，或您登出電腦時，會結束哪些項目。
- [疑難排解](/docs/troubleshooting/)：其他情況，以及回報問題時應附上的內容。
