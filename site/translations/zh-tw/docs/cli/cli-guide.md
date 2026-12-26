---
title: "使用命令列"
description: "取得 leapmux 命令、登入，並從 shell 控制代理程式、終端機與檔案。說明如何指定目標、讀取輸出，以及命令會拒絕的操作。"
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

`leapmux` 命令讓您在 shell 中完成應用程式裡的操作：啟動代理程式、傳送訊息、開啟終端機，並顯示各個代理程式與終端機正在執行的工作。`lmx` 是此命令的簡稱。

## 取得命令 {#get-the-command}

| 使用位置 | 需要的步驟 |
| --- | --- |
| LeapMux 的分頁中 | 無。命令已經可用，而且已登入。 |
| 您自己的終端機，使用 macOS 版 LeapMux Desktop | 開啟 **Preferences → Developer Tools**，然後啟用 **Terminal**。請參閱[設定開發者工具](/docs/cli/developer-tools/)。 |
| 您自己的終端機，使用 Windows 版或以 `.deb` 套件安裝的 LeapMux Desktop | 無。安裝程式已加入此命令。 |
| 其他任何電腦 | [安裝 `leapmux` 命令](/docs/getting-started/installation/)。 |

若要確認您的 shell 能找到此命令，請執行 `leapmux --version`。

LeapMux Desktop 的 `.AppImage` 不包含此命令，因此其中的分頁也沒有此命令。如需處理方式的說明，請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

## 登入 {#sign-in}

在 LeapMux 的分頁中使用命令時，不需要登入。LeapMux 在同一台電腦上執行時（使用 Solo 模式的 LeapMux Desktop，或執行 `leapmux up`），也不需要登入。

若要使用另一台機器上的 Hub，請登入一次。將下列位址替換為您的 Hub 的位址：

```sh
leapmux auth login --hub https://hub.example.com
```

瀏覽器會開啟，並要求您核准此命令。在沒有瀏覽器的機器上，請加上 `--device-code`。命令隨即會輸出一個位址與一組代碼，您可以在另一部裝置上開啟該位址並輸入代碼。

- **有效期間：**\ 登入資訊會在您使用時自動續期。如果連續 {{< duration refresh-token >}}未使用，登入資訊就會失效；無論如何，最長都不會超過 {{< duration absolute-cap >}}。
- **允許的操作：**\ 您可以執行的所有操作，但管理 Hub 與設定開發者工具除外。若要限制允許的範圍，請列出權限，例如 `--scope "file:read git:read"`。如需所有權限的說明，請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。
- **每個 Hub 一筆登入資訊：**\ 重新登入同一個 Hub 時，舊的登入資訊就會失效。若要保留兩者，請在使用第二筆登入資訊的每個命令中，將變數 `LEAPMUX_CONTROL_CONFIG_DIR` 設定為新的資料夾。
- **多個 Hub：**\ `leapmux auth list` 會顯示您的登入資訊，`leapmux auth use <url>` 會指定預設要使用的 Hub，而 `leapmux auth logout` 會登出。

對於不需要您操作即可執行的工作，請使用權杖（token）。如需操作方式，請參閱[從 CI 執行代理程式](/docs/guides/run-in-ci/)。

## 執行幾個入門命令 {#run-your-first-commands}

下列命令會啟動代理程式、交付一項任務，然後將其關閉。請在 LeapMux 的分頁中執行，或在執行 LeapMux 的電腦上從您自己的終端機執行。請從專案的資料夾開始：

1. 顯示您的工作空間與其中的分頁：

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   分頁前面的 8 個字元是其 ID 的開頭。

2. 啟動代理程式並指定標題：

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   代理程式會在應用程式中以分頁開啟。在您自己的終端機中，如果您有[多個工作空間](#where-a-new-tab-opens)，請加上 `--workspace <title>`。

3. 傳送訊息給代理程式，並等待回覆：

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   命令會輸出代理程式的最後一則回覆。如果代理程式需要先取得您的核准，命令會以結束代碼 6 停止。請在應用程式中回應代理程式，或使用 [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve)。

4. 關閉代理程式。`--worktree keep` 會讓您的檔案與分支保持原狀：

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` 會說明每個命令並提供範例，[命令參考資料](/docs/reference/commands/)也包含相同的內容。

## 指定目標 {#choose-a-target}

`<agent>`、`<terminal>`、`<workspace>` 或 `<worker>` 等引數可以採用下列任一形式：

| 形式 | 範例 | 選取的對象 |
| --- | --- | --- |
| ID，或 ID 的開頭 | `87a1` | 具有此 ID 的物件。請至少使用 4 個字元。 |
| 標題或名稱 | `tests` | 具有此標題或名稱的分頁、工作空間或 Worker。不區分大小寫。 |
| `id:`、`title:` 或 `name:` | `name:build-box` | 僅限 ID、分頁或工作空間的完整標題，或 Worker 的完整名稱。請在指令碼中使用此形式。 |
| `ssh:<host>` | `ssh:gpu-box` | [透過 SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) 連線的機器 |
| `self` | `self` | 在分頁中：分頁本身，或其所屬的 tile、工作空間或 Worker |
| `parent`、`children` | `children` | 在代理程式的分頁中：啟動該代理程式的代理程式，或該代理程式所啟動的代理程式 |

當標題符合多個分頁時，命令不會變更任何內容，只會列出這些分頁。請使用 ID，或加上 `--workspace <workspace>`。

### 新分頁的開啟位置 {#where-a-new-tab-opens}

在分頁中，新的代理程式或終端機會在該分頁旁邊開啟，並使用相同的機器與相同的資料夾。在您自己的終端機中，請指定開啟位置：

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- 只有一個 Worker 在線上時，可以省略 `--worker`；只有一個工作空間時，可以省略 `--workspace`。
- 使用此電腦上的 LeapMux 且未指定 `--worker` 時，可以省略 `--dir`。分頁隨即會在您的 shell 目前所在的資料夾中開啟。
- 以 `~` 開頭的路徑請加上引號。如果沒有引號，您的 shell 會將 `~` 替換為本機的家目錄，而該路徑在另一台機器上並不正確。
- 當您親自輸入命令時，應用程式會切換至新分頁。由指令碼或代理程式執行的命令會在背景開啟分頁。`--focus` 與 `--no-focus` 可以變更此行為。

若不想在每個命令中重複相同的旗標，請使用 `leapmux context use --worker build-box --workspace Shop` 儲存這些旗標。`leapmux context show` 會輸出已儲存的值，`leapmux context clear` 會移除這些值。分頁中的命令則改為使用該分頁的工作空間與機器。

## 讀取輸出 {#read-the-output}

| 旗標 | 輸出 |
| --- | --- |
| 無 | 供人閱讀的表格與文字 |
| `-q` | 僅輸出 ID，每行一個 |
| `--json` | 一行 `{"data": …}`，失敗時則為 `{"error": …}` |
| `--format ndjson` | 不含外層 `data` 的 JSON，每行一個物件 |
| `--format tsv` | 以定位字元（tab）分隔的欄 |

使用 `--json` 時，結果與錯誤都會傳送至標準輸出。下列範例會輸出目前正在工作的所有代理程式的標題：

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

指令碼也可以使用結束代碼。[CLI 參考資料](/docs/reference/cli-reference/#exit-codes)列出每個代碼與處理方式。

## 命令會拒絕的操作 {#what-a-command-refuses}

有 5 項檢查可以保護您的工作，避免受到錯誤命令的影響。錯誤訊息會告訴您要加上哪個旗標，或要先執行哪個命令：

| 命令將執行的操作 | 結束代碼 | 仍要執行時 |
| --- | --- | --- |
| 關閉執行該命令的分頁、tile、視窗或工作空間 | 5 | `--allow-self` |
| 關閉或重新啟動正在工作的分頁 | 5 | `--allow-busy` |
| 關閉釘選的分頁，包括單獨關閉，以及隨其父分頁、tile 或視窗一起關閉 | 1 | 先執行 `leapmux tab unpin <tab>` |
| 關閉 worktree 的最後一個分頁，或關閉某個分支的最後一個分頁，而該分支的變更沒有其他副本 | 2 | `--worktree keep`、`push` 或 `discard` |
| 刪除沒有其他副本的提交，或刪除含有未提交的變更的 worktree | 5；使用 `--worktree discard` 時為 2 | `--force` |

- `keep` 會讓檔案與分支保持原狀。`push` 會先推送分支的最後一次提交。此選項不會提交您的變更，這些變更會保留在檔案中。`discard` 會刪除 worktree 及其分支。如需這些選項的說明，請參閱[關閉與刪除 worktree](/docs/workspace/close-and-delete-worktrees/)。
- `git branch delete`、`worktree remove` 與 `--worktree discard` 會輸出已刪除分支原本的提交 ID，以及用來還原該分支的命令。
- 關閉分頁時，其子分頁也會一併關閉，包括其他機器上的子分頁。會一併關閉子分頁的命令只接受 `--worktree keep`。

在分頁中，只進行讀取的命令如果未指定目標，就會使用該分頁本身。會變更代理程式、終端機、分頁、tile 或工作空間的命令則一律需要指定目標。

## 如果發生問題 {#if-something-goes-wrong}

執行 `leapmux doctor`。此命令會檢查本機服務、Hub、您的登入資訊，以及您的 Worker。

- **「no Hub selected」：**\ 命令不知道要使用哪個 Hub。請傳入 `--hub <url>`，或登入。[Hub 的解析順序](/docs/reference/cli-reference/#hub-resolution-order)列出命令尋找的位置。在分頁中，[少數命令](/docs/cli/inside-a-tab/#what-a-tab-cannot-do)需要您自己的登入資訊。
- **命令未顯示您自己電腦上的 LeapMux：**\ 登入某個 Hub 之後，命令就會使用該 Hub。若要使用您自己的電腦，請在該電腦的分頁中執行命令，或以 `leapmux auth logout` 登出該 Hub。
- **命令拒絕 Worker 的金鑰：**\ 接受之前，請先[檢查金鑰](/docs/machines/workers/#when-the-key-of-a-machine-changed)。
- **以 `-` 開頭的訊息被當成未知旗標而失敗：**\ 在訊息前面加上 `--`，例如 `leapmux agent send tests -- "-v is the verbose flag"`。

## 相關頁面 {#related}

- [設定開發者工具](/docs/cli/developer-tools/)：在每台機器上安裝命令、命令的自動完成功能與技能。
- [等待代理程式、終端機與事件](/docs/cli/waits-and-events/)：撰寫指令碼的下一步。
- [存取另一台機器上的服務](/docs/machines/tunnels/)：使用 `leapmux tunnel` 開啟另一台機器的連接埠。
- [CLI 參考資料](/docs/reference/cli-reference/)：簡稱、結束代碼、變數與檔案。
