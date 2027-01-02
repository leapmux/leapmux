---
title: "CLI 參考資料"
description: "查詢適用於所有 leapmux 命令的資訊：簡稱、全域旗標、結束代碼、尋找 Hub 的方式、環境變數，以及命令所使用的檔案。"
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

本頁列出適用於所有 `leapmux` 命令的資訊。如需單一命令的引數與旗標，請使用[命令參考資料](/docs/reference/commands/)。若要學習此命令的用法，請從[使用命令列](/docs/cli/cli-guide/)開始。

## 頂層命令群組與全域旗標 {#top-level-command-groups-and-global-flags}

`leapmux --help` 會顯示相同的群組：

| 群組 | 命令 | 參考資料 |
|---|---|---|
| Daily Work | `tree`, `digest`、`search`、`show`、`workspace`、`section`、`tab`、`agent`、`artifact`、`terminal`、`browser`、`computer`、`events`、`notify`、`notification`、`usage`、`memory`、`role`、`automation` | [工作空間與分頁](/docs/reference/commands/workspaces-and-tabs/)、[搜尋](/docs/reference/commands/search/)、[代理程式](/docs/reference/commands/agents/)、[artifact](/docs/reference/commands/artifacts/)、[終端機](/docs/reference/commands/terminals/)、[瀏覽器](/docs/reference/commands/browser/)、[電腦](/docs/reference/commands/computer/)、[事件](/docs/reference/commands/workers-and-events/)、[用量](/docs/reference/commands/usage/)、[共享記憶與角色](/docs/reference/commands/memory/)、[自動化](/docs/reference/commands/automations/) |
| Files & Git | `file`、`git`、`worktree` | [Git 與檔案](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`、`window`、`layout` | [版面配置與視窗](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`、`doctor`、`auth`、`context`、`settings`、`worker`、`ssh`、`tunnel`、`setup` | [驗證與工作階段](/docs/reference/commands/auth-and-session/)、[Worker](/docs/reference/commands/workers-and-events/)、[開發者工具](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`、`rpc`、`recover` | [管理](/docs/reference/commands/admin/)、[rpc](/docs/reference/commands/auth-and-session/)、[復原](/docs/reference/commands/recover/) |
| Meta | `guide`、`skill`、`version`、`commands`、`completion`、`help` | [開發者工具](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`、`up`、`down` | [Daemon](/docs/reference/commands/daemon/) |

`up` 是 `daemon solo start` 的簡寫，`down` 則是 `daemon solo stop` 的簡寫。`rpc` 會呼叫 Hub 或 Worker 中沒有專屬命令的程序（procedure）。此命令不會進行其他命令所執行的任何[安全檢查](/docs/cli/cli-guide/#what-a-command-refuses)。

程式可以讀取相同的資訊：`leapmux commands [prefix] --json` 會輸出每個命令及其引數、旗標與範例。`--compact` 會省略說明、範例與選用旗標。`leapmux guide` 會輸出供程式開發代理程式使用的指南。

### 全域旗標 {#global-flags}

| 旗標 | 預設值 | 作用 |
|---|---|---|
| `--hub <url>` | 請參閱 [Hub 的解析順序](#hub-resolution-order) | 使用此 Hub |
| `--ssh <target>` | 無 | [透過 SSH](/docs/cli/remote-commands/) 使用此機器：已儲存的主機、`~/.ssh/config` 中的主機、`user@host[:port]` 或 `ssh://…` |
| `--via-worker <worker>` | 由命令選擇 | 指定執行 `ssh` 的 Worker |
| `--json` | 關閉 | 每個結果輸出一行 JSON |
| `--format <format>` | `text` | `text`、`json`、`ndjson` 或 `tsv` |
| `-q`、`--quiet` | 關閉 | 只輸出 ID，每行一個 |
| `--fields <names>` | 全部 | 只輸出這些欄或欄位，以逗號分隔 |
| `--no-header` | 關閉 | 省略表格的標題列 |
| `-w`、`--wide` | 關閉 | 輸出完整的 ID 與較長的值 |
| `--color <when>` | `auto` | `auto`、`always` 或 `never` |
| `-v`、`--version` | | 輸出程式的版本。只有 `leapmux` 本身接受此旗標。 |

請勿將 `--quiet` 與 `--json` 或 `--format` 一起使用。少數命令會拒絕其中某些旗標。如需清單，請參閱[命令參考資料](/docs/reference/commands/)。

`leapmux version` 也會輸出 Hub 與 Worker 的版本。

### 簡稱 {#short-names}

這些簡稱會維持不變，因此可以在指令碼中使用。您自行縮短的名稱（例如以 `works` 代表 `workspace`），在之後的版本中可能會同時符合兩個命令。

| 簡稱 | 命令 |
|---|---|
| `lmx` | `leapmux` |
| `ag`、`term`、`br`、`cu` | `agent`、`terminal`、`browser`、`computer` |
| `ws`、`wt`、`wk`、`win` | `workspace`、`worktree`、`worker`、`window` |
| `ev`、`notif`、`tun`、`ctx` | `events`、`notification`、`tunnel`、`context` |
| `pref`、`prefs`、`skills` | `settings`、`settings`、`skill` |
| `overview`、`ps` | `tree` |
| `ls`、`mv`、`cat` | `list`、`move`、`read` |
| `rm` | `close`、`delete` 或 `remove`，視該群組提供哪一個而定 |
| `new` | `create` |
| `agent req`、`agent msg`、`agent q` | `agent requests`、`agent messages`、`agent queue` |
| `file grep`、`file find` | `file search`、`file glob` |
| `tunnel fwd`、`tunnel nc` | `tunnel forward`、`tunnel connect` |

### 時間長度 {#durations}

`--timeout` 這類旗標接受 `ms`、`s`、`m` 與 `h`，例如 `90s` 或 `1h30m`。`daemon` 命令與設定檔另外也接受 `d` 與 `w`，而且在這些地方，沒有單位的數字表示秒數。

## 結束代碼 {#exit-codes}

所有命令都使用下列結束代碼。使用 `--json` 時，失敗的命令會將 `{"error": …}` 輸出至標準輸出，其中包含 `code`、`message`、`hints` 與 `retryable` 欄位。

| 結束代碼 | 錯誤中的 `code` | 說明 | 處理方式 |
|---|---|---|---|
| 0 | | 成功 | 繼續。 |
| 1 | `invalid_argument`、`conflict`、`internal`、`version_mismatch` | Hub、Worker 或某項檢查拒絕了請求，或處理時發生錯誤。 | 查看訊息。如果是 `conflict`，請查看目前的狀態。以相同的 `--request-id` 傳送不同的訊息，也會產生 `conflict`。 |
| 2 | `usage` | 命令列有誤，或缺少必要的選項。LeapMux 未傳送任何內容。 | 修正命令。 |
| 3 | `not_logged_in`、`permission_denied` | 沒有有效的登入資訊，或缺少權限 | 重新登入，或使用具有更多權限的權杖（token）。 |
| 4 | `not_found`、`ambiguous_target` | 沒有符合的物件，或有多個符合的物件。 | 使用 ID。 |
| 5 | `self_target_refused`、`tab_busy_refused` | 該命令會關閉自己所在的分頁，或停止執行中的工作。 | 等待，或加上訊息中顯示的旗標。 |
| 5 | `agent_waiting` | 代理程式正在等待回答，因此未傳送您的訊息。 | 執行 `leapmux agent requests`。 |
| 5 | `browser_refused` | Worker 拒絕了 `browser` 命令。 | 查看訊息中的原因。 |
| 5 | `computer_refused` | Worker 拒絕了 `computer` 命令。 | 查看訊息中的原因。 |
| 5 | `conflict` | `git branch delete` 或 `worktree remove`：刪除會導致提交記錄或未提交的變更遺失。 | 保留這些工作成果，或在檢查後加上 `--force`。 |
| 5 | `conflict` | `file put` 或 `file get`：目的地已存在。`worker exec`：狀態檔案已存在。`worktree preview` 或 `verify`：某個 checkout 已變更，或缺少 `--allow-transfer`。`worktree overlap --fail-on conflict`：未能測試所有合併。`worktree forget`：該次執行可能仍在進行中。 | 選擇其他檔案，或就訊息詢問的事項做出決定。 |
| 6 | `timeout`、`not_found`、`conflict`，或沒有錯誤 | 等待在條件成立之前就已結束。如果是 `not_found`，表示分頁已關閉，或有人移除了訊息。如果是 `conflict`，表示沒有任何回覆符合結構描述（schema）。 | 查看代理程式或終端機。 |
| 7 | `worker_offline`、`unavailable` | 目前無法使用 Hub 或 Worker。`retryable` 為 `true`。 | 稍後再試一次。 |
| 7 | | `worktree overlap`、`verify` 或 `cancel`：結果未涵蓋所有 checkout 或機器。 | 查看結果中的涵蓋範圍。 |
| 8 | | 僅限 `daemon <mode> status`：服務已停止。 | |
| 130 | | 您按下了 `Ctrl+C`。在此情況下，`leapmux events` 會以代碼 0 結束。 | |

有兩個命令會傳回其他代碼：

- `worker exec` 會以其所執行程式的代碼結束。使用 `--json` 時，如果該程式失敗，則以代碼 1 結束。
- 服務執行時，`daemon <mode> status` 會以代碼 0 結束，即使 Worker 目前未連線至其 Hub 也一樣。如果服務失敗或沒有回應，則以代碼 1 結束。

Worker 正在下載瀏覽器時，以及 Worker 沒有可以運作的瀏覽器時，`browser` 命令也會以代碼 7 結束。

## Hub 的解析順序 {#hub-resolution-order}

命令會使用下列來源中第一個存在的來源：

| 順序 | 來源 | 備註 |
|---|---|---|
| 1 | `--hub <url>` | 在分頁中也適用。`browser`、`computer`、`artifact publish`、`artifact revise`、`artifact group publish`、指定檔案或資訊清單的 `artifact group revise` 與 `artifact group create` 在分頁中會拒絕此旗標，而 `admin` 無法在分頁中執行。 |
| 2 | 分頁 | `LEAPMUX_CONTROL_SOCK` 會將分頁中的命令連線至該分頁的 Worker。 |
| 3 | `LEAPMUX_HUB` | |
| 4 | 已儲存的 Hub | 使用 `leapmux context use --hub <url>` 或 `leapmux auth use <url>` 儲存。 |
| 5 | 唯一的登入資訊 | 在此電腦上剛好只有一筆已儲存的登入資訊時使用。 |
| 6 | 此電腦上的 LeapMux | 只有在沒有任何已儲存的登入資訊時才使用。命令會依序尋找執行中的 `solo`、`dev` 與 `hub`。 |

設定 `LEAPMUX_CONTROL_CONFIG_DIR` 或 `LEAPMUX_CONTROL_STATE_DIR` 時，會停用最後一個來源。

如果沒有任何符合的來源，命令會失敗並顯示「no Hub selected」（未選取 Hub）。此時，許多命令可以使用 `--ssh` [在沒有 Hub 的情況下運作](/docs/cli/remote-commands/#without-a-hub)。

## Worker 的解析順序 {#worker-resolution-order}

在單一 Worker 上執行的命令，會使用下列項目中的第一個：

1. `<worker>` 引數、`--worker` 或 `--ssh`
2. `LEAPMUX_SSH`
3. 分頁的 Worker
4. 您使用 `leapmux context use --ssh <host>` 或 `leapmux context use --worker <worker>` 儲存的機器
5. 您唯一在線上的 Worker

`file put` 與 `file get` 一律需要 `--worker` 或 `--ssh`。執行 `leapmux agent open --role <role>` 時，如果該角色是帳號角色、其中的每個代理程式都只允許同一個確切指定的 Worker，且既未指定 `--worker` 也未指定 `--ssh`，命令會使用該 Worker（儲存庫角色不會變更已選取的 Worker）。如果未指定 `--worker` 或 `--ssh`，`agent search`、`usage` 與[搜尋 artifact 或群組的命令](/docs/workspace/artifacts/#read-from-another-worker)都會搜尋您所有在線上的 Worker。

## 本機服務 {#local-services}

`leapmux daemon <mode>` 用來控制此電腦上的 LeapMux。模式可以是 `solo`、`hub`、`worker` 或 `dev`。如需各種模式的比較，請參閱[執行模式](/docs/self-hosting/run-modes/)；如需步驟的說明，請參閱[以服務方式執行](/docs/self-hosting/services/)。[daemon 命令](/docs/reference/commands/daemon/)與 [recover 命令](/docs/reference/commands/recover/)都有列出所有旗標的頁面。

| 命令 | 作用 |
|---|---|
| `daemon <mode> start` | 如果服務不存在則先安裝，接著啟動服務，並等待服務就緒 |
| `daemon <mode> stop` | 停止服務，並等待服務完全停止 |
| `daemon <mode> restart` | 停止後，再以服務的形式重新啟動 |
| `daemon <mode> status` | 輸出狀態、位址與最近一次失敗 |
| `daemon <mode> logs` | 輸出最近一次啟動的記錄檔。`-f` 會持續顯示新內容。 |
| `daemon <mode> enable` | 安裝服務，以便在登入時或開機時啟動，但不會立即啟動服務 |
| `daemon <mode> disable` | 移除服務。請先停止服務。 |
| `daemon <mode> run` | 不使用服務，直接在前景執行，適用於容器 |
| `daemon worker register` | 將此電腦註冊為 Worker，但不會啟動 |
| `daemon worker deregister` | 移除此電腦上已停止 Worker 的註冊資料 |
| `daemon worker cross-worker-pins` | 列出並移除此 Worker 所儲存的其他 Worker 的金鑰 |
| `daemon worker browser` | 安裝並檢查瀏覽器分頁所使用的瀏覽器 |
| `daemon worker computer` | 安裝並檢查[電腦分頁](/docs/workspace/computer-setup/)所使用的程式，並啟用或停用 Computer Use |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` 會輸出一行 `{"data": <report>}`。無法取得的值為 `null`。

| 欄位 | 值 |
|---|---|
| `instance_id`、`mode` | 文字 |
| `execution` | `service` 或 `foreground` |
| `startup` | `login` 或 `boot` |
| `configured` | 服務符合其已儲存的設定時為 `true` |
| `process` | `state`、`pid` 與 `started_at`。狀態為 `starting`、`running`、`stopping`、`stopped`、`failed` 或 `unresponsive`。 |
| `readiness` | `starting`、`ready`、`ready_for_setup` 或 `failed` |
| `url` | 在瀏覽器中開啟的位址。如果是 Worker、服務已停止，或沒有 TCP 位址，則為 `null` |
| `registration` | `state`、`worker_id` 與 `hub_url`。狀態為 `not_applicable`、`unregistered`、`pending`、`registered` 或 `invalid`。 |
| `worker_key_sha256` | Worker 的[金鑰摘要](/docs/machines/workers/#when-the-key-of-a-machine-changed)，也適用於 `solo` 與 `dev` 模式的 Worker |
| `connection` | `state` 與 `last_error`。狀態為 `not_applicable`、`pending_setup`、`connecting`、`connected` 或 `disconnected`。 |
| `attempt` | 最近一次啟動：`id`、`started_at`、`ended_at`、`exit_code`、`error` 與 `log_path` |
| `diagnostics` | 記錄檔摘錄的清單，每則摘錄都有 `kind`、`title`、`body` 與 `source` |

### 取消註冊 Worker 的 3 個命令 {#three-commands-that-deregister-a-worker}

| 命令 | 適用的 Worker | 執行位置 |
|---|---|---|
| `leapmux daemon worker deregister` | 此電腦的 Worker | 在該電腦上，且必須先停止 Worker。此命令也會刪除已儲存的認證資訊，但會保留對話。 |
| `leapmux worker deregister <worker>` | 您的其中一個 Worker | 任何位置，使用您自己的登入資訊 |
| `leapmux admin worker deregister <worker>` | 任何使用者的 Worker | 在分頁之外，以管理員身分執行 |

## 環境變數 {#environment-variables}

### 為命令設定的變數 {#variables-that-you-set-for-a-command}

| 變數 | 作用 |
|---|---|
| `LEAPMUX_HUB` | 未指定 `--hub`，且命令不是在分頁中執行時，所使用的 Hub |
| `LEAPMUX_SSH` | 未指定 `--ssh` 與 `--worker` 時，所使用的 SSH 機器 |
| `LEAPMUX_CONTROL_CONFIG_DIR` | 存放[此命令所有檔案](#files-of-the-leapmux-command)的資料夾，包括已儲存的預設值、登入資訊與金鑰 |
| `LEAPMUX_CONTROL_STATE_DIR` | 只存放登入資訊與金鑰的資料夾 |
| `LEAPMUX_CONTROL_NO_PROMPT` | 設為任何值時，命令絕不會提出問題，也不會顯示進度動畫。需要回答時，命令會失敗。代理程式分頁與 `CI=true` 具有相同的效果。 |
| `LEAPMUX_FOCUS_NEW` | `1` 會立即顯示每個新分頁，`0` 則在背景開啟新分頁。`--focus` 與 `--no-focus` 優先。 |
| `LEAPMUX_NO_CONTROL_HANDOFF` | 設為任何值時，分頁中的 `leapmux` 會自行執行每個命令。未設定時，其他版本會將命令轉交給該分頁的版本。 |
| `NO_COLOR`、`CLICOLOR_FORCE` | 在 `--color` 為 `auto` 時，停用或啟用色彩 |
| `XDG_CONFIG_HOME`、`XDG_DATA_HOME`、`XDG_STATE_HOME`、`XDG_CACHE_HOME`、`XDG_RUNTIME_DIR` | 變更 [LeapMux 資料夾](#files-and-directories)的位置。每個值都必須是完整路徑。 |
| `LEAPMUX_RUNTIME_DIR` | 存放 socket 的資料夾。LeapMux 回報 socket 的路徑過長時，請設定較短的路徑。 |

**若要讓指令碼與您自己的登入資訊分開，請只設定 `LEAPMUX_CONTROL_CONFIG_DIR`，並指向新的資料夾。**\ 只設定 `LEAPMUX_CONTROL_STATE_DIR` 並不足夠，因為命令仍會讀取您自己的 `context.json`。如果您曾在其中儲存 Hub，命令會使用該 Hub，而不是新登入的 Hub。

### 分頁中的變數 {#variables-in-a-tab}

LeapMux 會在每個代理程式與終端機中設定下列變數。您可以讀取這些變數，但請勿設定。

| 變數 | 設定於 | 值 |
|---|---|---|
| `LEAPMUX_DIR` | 全部 | [存放暫存檔案的資料夾](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | 全部 | `leapmux` 所連線的 socket |
| `LEAPMUX_CONTROL_TOKEN` | 全部 | 此分頁的認證資訊 |
| `LEAPMUX_CONTROL_USER_ID` | 全部 | 您的使用者 ID |
| `LEAPMUX_CONTROL_WORKER_ID` | 全部 | 該分頁的 Worker |
| `LEAPMUX_CONTROL_CLI` | 全部，但使用 `.AppImage` 時除外 | 與 Worker 相符的 `leapmux` 的完整路徑 |
| `LEAPMUX_CONTROL_WORKING_DIR` | 全部 | 分頁啟動時所在的資料夾 |
| `LEAPMUX_CONTROL_TAB_ID`、`LEAPMUX_CONTROL_TAB_TYPE` | 全部，但 Quake 終端機除外 | 分頁的 ID，以及 `agent` 或 `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | 終端機 | 終端機的 ID |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | 代理程式 | 代理程式，也是 `--provider` 的預設值 |

由其他分頁開啟的分頁，絕不會取得原分頁的值。

### Worker 的變數 {#variables-of-a-worker}

Worker 會在啟動時讀取下列變數。如需為服務設定變數的說明，請參閱[以服務方式執行](/docs/self-hosting/services/)。

| 變數 | 作用 |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`、`LEAPMUX_SHELLS` | 指定[終端機分頁的 shell](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | 您未選擇模型時，新代理程式所使用的模型。`<AGENT>` 為 `CLAUDE`、`CODEX`、`COPILOT`、`ANTIGRAVITY`、`GROK`、`MUSE`、`DEVIN`、`OPENCODE`、`COMMANDCODE`、`PI`、`OHMYPI`、`HERMES`、`ZCODE`、`QODER` 或 `DEEPSEEK_HARNESS`。 |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | 您未選擇推理強度時，新代理程式所使用的推理強度，適用於相同的代理程式。對於 Claude Code，只有在您同時設定或選擇模型時才有效。 |
| `LEAPMUX_ZCODE_SCRIPT`、`LEAPMUX_ZCODE_NODE` | LeapMux 找不到 ZCode 時，`zcode.cjs` 的路徑，以及用來執行該檔案的 Node.js |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | 含有 GitHub CLI 登入資訊的資料夾的完整路徑。`leapmux worktree inspect --verbose` 會使用該登入資訊讀取 pull request 及其檢查結果。Worker 不會為此使用任何其他 GitHub 登入資訊。 |

執行 `ssh` 的程式（Worker 或 `leapmux` 命令）也會讀取下列變數：

| 變數 | 作用 |
|---|---|
| `LEAPMUX_SSH_CONFIG` | 用來取代 `~/.ssh/config` 的其他檔案 |
| `LEAPMUX_SSH_KNOWN_HOSTS` | 用於已知主機金鑰的其他檔案 |
| `LEAPMUX_SSH_WORKER_BINARY` | 此電腦上要複製至 SSH 機器的 `leapmux` 程式 |
| `LEAPMUX_RELEASES_URL` | 發行檔案的 HTTPS 位址。預設值為 `https://leapmux.dev/releases`。 |
| `LEAPMUX_CHANNEL` | `default`、`stable` 或 `prerelease`。開發組建使用 `prerelease`，發行版本使用 `default`。 |

Hub 或 Worker 的大多數選項，也都有以 `LEAPMUX_HUB_` 或 `LEAPMUX_WORKER_` 開頭的變數。名稱中含有句點的選項（例如 `storage.type`）則沒有。如需所有選項的清單，請參閱[設定選項參考資料](/docs/self-hosting/configuration-reference/)。容器也會讀取 [`LEAPMUX_MODE`](/docs/self-hosting/containers/)。

## 檔案與目錄 {#files-and-directories}

LeapMux 為您的作業系統帳號儲存的檔案，位於下列 5 個資料夾中：

| 資料夾 | macOS 與 Linux | Windows | `XDG_*` 變數 |
|---|---|---|---|
| 設定（config） | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| 資料（data） | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| 狀態（state） | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| 快取（cache） | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| 執行階段（runtime） | `/tmp/leapmux-<uid>` | 臨時資料夾中的資料夾 | `$XDG_RUNTIME_DIR/leapmux` |

### Hub 與 Worker 的檔案 {#files-of-a-hub-and-a-worker}

`<mode>` 為 `solo`、`hub`、`worker` 或 `dev`。`<data>` 為該模式的資料目錄。在 `solo` 與 `dev` 中，資料目錄與狀態目錄各包含 `hub` 資料夾與 `worker` 資料夾，用來存放這兩個元件的檔案。

| 檔案 | 內容 |
|---|---|
| `<config>/<mode>/<mode>.yaml` | 您的選項。沒有此檔案時，LeapMux 也能運作。 |
| `<data>/` | 預設為您帳號的資料目錄底下的 `<mode>` 資料夾。`--data-dir` 可以指定其他資料夾。 |
| `<data>/hub.db` | 使用 SQLite 的 Hub 資料庫 |
| `<data>/encryption.key` | Hub 的金鑰檔案。請妥善保密。 |
| `<data>/worker.db` | Worker 的對話、佇列與終端機，以及您所有工作空間的標題與共享記憶 |
| `<data>/credentials.json` | Worker 的註冊資訊，包含其私密金鑰。請妥善保密。 |
| `<data>/lifecycle/` | 鎖定檔案與執行中服務的狀態。請勿編輯。 |
| `<state>/<mode>/service.yaml` | 服務已儲存的設定 |
| `<state>/<mode>/logs/` | 本次啟動與前 10 次啟動的記錄檔 |
| `<state>/<mode>/pending-registration.json` | 尚未完成的註冊，包含私密金鑰。註冊成功，或 Hub 拒絕註冊時，LeapMux 會刪除此檔案。 |
| `<state>/<mode>/cross-worker-pins.json` | 此 Worker 所信任的其他 Worker 的金鑰 |
| `<state>/worker-directories/` | 記錄這台電腦上每個 Worker 的資料目錄位置。`leapmux daemon worker computer` 會透過這些記錄找到 Worker。 |
| `<data>/hub.db.setup.lock`、`<data>/worker.db.setup.lock` | 空檔案。這些檔案確保同一時間只有一個程式建立或更新資料庫。 |
| `<runtime>/…/hub.sock`、`endpoints.json` | 執行中服務的本機 socket 及其位址 |

如果您選取的資料目錄位於您帳號的資料目錄之外，狀態會存放在 `<state>/instances/<id>/` 中。指令碼必須使用 `status --json` 讀取狀態，不得從這些檔案讀取。

在 Solo 模式中，LeapMux Desktop 使用 `solo` 模式的檔案，但會將[自己的記錄檔](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)寫入 `<state>/desktop/logs/`。

### `leapmux` 命令的檔案 {#files-of-the-leapmux-command}

| 檔案 | 內容 |
|---|---|
| `<config>/control/context.json` | `leapmux context use` 所儲存的值 |
| `<config>/control/ssh-hosts.json` | 由此命令自行連線的 SSH 機器 |
| `<state>/control/credentials/<hub>.json` | 您在某個 Hub 的登入資訊。請妥善保密。 |
| `<state>/control/<hub>/pins.json` | 此命令所信任的 Worker 金鑰 |

`LEAPMUX_CONTROL_CONFIG_DIR` 會取代 `<config>/control` 與 `<state>/control` 這兩個資料夾。`LEAPMUX_CONTROL_STATE_DIR` 只會取代 `<state>/control`，即使您同時設定這兩個變數也一樣。

### 下載項目 {#downloads}

`<cache>/browser/chrome/` 存放瀏覽器分頁所使用的瀏覽器，`<cache>/ssh-binaries/` 則存放供 SSH 機器使用的程式。您可以刪除這兩個資料夾，LeapMux 會重新下載其中的內容。

`<cache>/computer/` 存放電腦分頁所使用的程式。刪除後，請執行 `leapmux daemon worker computer install` 重新安裝。

如需備份的說明，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

## 相關頁面 {#related}

- [命令參考資料](/docs/reference/commands/)：各個命令的引數與旗標。
- [設定選項參考資料](/docs/self-hosting/configuration-reference/)：Hub 與 Worker 的選項。
- [等待代理程式、終端機與事件](/docs/cli/waits-and-events/)：在指令碼中使用結束代碼。
