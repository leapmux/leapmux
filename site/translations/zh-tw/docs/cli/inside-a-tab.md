---
title: "分頁內的命令"
description: "LeapMux 的分頁為代理程式或指令碼提供的內容：leapmux 命令、登入資訊，以及存放暫存檔案的資料夾。同時說明分頁無法執行的操作。"
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

在 LeapMux 分頁中執行的代理程式或指令碼，不需要任何設定就能使用 `leapmux` 命令。本頁說明分頁為命令提供的內容、分頁會拒絕的操作，以及指令碼如何向您回報工作狀況。

## 分頁為命令提供的內容 {#what-a-tab-gives-to-a-command}

- **命令：**\ `leapmux` 與 `lmx` 位於 `PATH` 中，版本與該機器相符。只有 LeapMux Desktop 的 `.AppImage` 不包含這兩個命令。
- **登入資訊：**\ Worker 持有一份您帳號的認證資訊，供其所有分頁共用。存取範圍涵蓋您的所有工作空間與機器，而不只是這個分頁。該 Worker 上最後一個代理程式或終端機關閉時，此認證資訊就會失效。
- **預設值：**\ `self` 是分頁本身。新的代理程式或終端機會在該分頁旁邊開啟，並使用相同的機器與相同的資料夾。
- **存放暫存檔案的資料夾：**\ [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) 包含該資料夾的路徑。

若要查看命令是以哪個分頁的身分執行，請執行：

```sh
leapmux whoami
```

LeapMux 會透過環境變數傳遞這些資訊，例如 `LEAPMUX_CONTROL_TAB_ID`。[CLI 參考資料](/docs/reference/cli-reference/#variables-in-a-tab)列出這些變數。請勿自行設定。

[Quake 終端機](/docs/workspace/terminals/#quake-terminal)屬於資料夾，而不屬於分頁。在該終端機中，`self` 是指終端機或機器。針對分頁或代理程式的命令則必須指定目標。

## 分頁無法執行的操作 {#what-a-tab-cannot-do}

分頁共用的認證資訊允許的操作，比您自己的登入資訊少：

- **管理：**\ `leapmux admin` 無法在分頁中執行。
- **工作空間：**\ 分頁無法建立、重新命名、封存或刪除一般的工作空間。建立、編輯或刪除[自動化](/docs/automations/)時，會透過 Worker 建立、重新命名或刪除該自動化專屬的工作空間。
- **您的帳號：**\ `leapmux settings`、`leapmux auth`、`leapmux worker rename`、`leapmux worker deregister`、`leapmux worker key` 與 `leapmux worker email-instructions` 不會使用分頁共用的認證資訊。在以 Solo 模式執行 LeapMux 的電腦上，這些命令可以使用。在另一台機器上，則必須先在該機器上執行 `leapmux auth login`。在此之後，該機器上的代理程式也可以使用這份登入資訊。
- **其他 Hub：**\ `leapmux browser` 與每個用來發布 artifact 的命令都會拒絕 `--hub`，因為這些命令代表此分頁執行。這些命令包括 `leapmux artifact publish`、`leapmux artifact revise`、`leapmux artifact group publish`、指定檔案或資訊清單的 `leapmux artifact group revise` 與 `leapmux artifact group create`。其他使用 `--hub` 的命令會使用您自己的登入資訊。
- **SSH 機器：**\ 只能使用 `leapmux ssh list` 與 `leapmux ssh get`。使用 `--ssh` 的命令可以使用已連線的機器。
- **自己的權限：**\ 代理程式無法回應自己提出的問題與核准要求。代理程式可以變更自己的模型與推理強度，但無法變更自己的權限。除了 `/clear` 與 `/compact` 之外，代理程式也無法傳送斜線命令給自己。由該代理程式開啟或變更的終端機、代理程式或自動化，也無法代為執行這些操作。不過，除了開啟自己的那個代理程式以外，代理程式可以對其他代理程式執行上述所有操作。
- **共享記憶的規則：**\ 代理程式可以讀取[共享記憶](/docs/workspace/shared-memory/)，並變更條目、角色、指示、共享記憶設定與啟動預設值。高影響的條目變更，以及所有對角色、指示、共享記憶設定或啟動預設值的變更，都會立即生效並在[需要您處理的分頁](/docs/workspace/attention/)中顯示審查卡片，即使在共享記憶已停用時也是如此。代理程式無法清除或延後審查卡片，無法回應遠端變更或檔案相符的提問，也無法連結儲存庫或匯入筆記。
- **分頁本身：**\ 分頁只有在使用 `--allow-self` 時，才能關閉或重新啟動自己。

若要了解此認證資訊的存取範圍，請參閱[信任模型](/docs/security/trust-model/)。

## 將暫存檔案存放在 LEAPMUX_DIR {#keep-scratch-files-in-leapmux_dir}

在每個代理程式與終端機中，變數 `LEAPMUX_DIR` 都包含儲存庫最上層的 `.leapmux` 資料夾的路徑。在儲存庫以外，該資料夾位於工作資料夾中。每個 worktree 都有自己的資料夾。

將檔案寫入其中的 `tmp` 資料夾，再將路徑傳遞給命令：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **撰寫 `${LEAPMUX_DIR:?}` 時加上 `:?`：**\ 如此一來，變數為空時命令就會停止。如果沒有這項檢查，`"$LEAPMUX_DIR/tmp"` 會變成 `/tmp`，而該機器上的所有程式都共用此資料夾。
- **提供完整路徑給其他代理程式，而不是變數：**\ 位於其他 worktree 的代理程式有不同的 `LEAPMUX_DIR`。`--file` 的引數則沒有問題，因為檔案是由您自己的 shell 讀取。
- **在 LeapMux 以外：**\ 請在儲存庫的資料夾中自行設定此變數：

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux 本身會使用下列資料夾：

| 資料夾 | 內容 | Git 是否忽略 |
| --- | --- | --- |
| `plans` | 代理程式每份計畫的副本 | 是 |
| `uploads` | LeapMux 為代理程式儲存的附件 | 是 |
| `ledgers` | 代理程式在長時間任務中保留的筆記 | 是 |
| `tmp` | 暫存檔案 | 是 |
| `conf` | 提交至 Git 的團隊設定，例如用於[儲存庫角色](/docs/workspace/shared-memory/#share-roles-in-a-repository)的 `roles.yaml` | 否 |

LeapMux 會將前 4 個資料夾新增至 `.git/info/exclude`，這是一份只存在於您的儲存庫副本中的忽略檔案清單。您的 `.gitignore` 不會變更。

## 開啟子分頁 {#open-child-tabs}

子分頁會顯示在側邊欄中的父分頁下方，並與父分頁一併關閉。代理程式啟動其他代理程式來協助時，會使用此功能，讓您看出哪些分頁屬於同一組：

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- 如果沒有 `--child`，新分頁就沒有父分頁。由代理程式開啟的分頁也是如此。
- `--parent <tab>` 會選取其他父分頁，在 LeapMux 以外的 shell 中也可以使用。只有代理程式或終端機可以作為父分頁。
- 透過 `--child` 或 `--parent` 開啟的分頁，一開始會採用 `--attention delegated`，因此在父分頁監督期間，該分頁的警示不會出現在使用者的通知中。若要直接通知使用者，請傳入 `--attention normal`；若要將該分頁的所有通知靜音，請傳入 `--attention muted`。
- `leapmux tab set-parent <tab> <parent>` 會將已開啟的分頁移至另一個分頁之下，而 `leapmux tab set-parent <tab> --top-level` 會再將該分頁移回最上層；若該分頁已委派，則會切換回 `normal`。兩個分頁必須位於同一個工作空間。
- `leapmux tab set-attention <tab> <normal|delegated|muted>` 會變更已開啟分頁的通知模式。

子分頁可以使用不同的資料夾、不同的 worktree 或不同的機器。

## 告知使用者目前的狀況 {#tell-the-user-what-happens}

使用 `--key` 為每個指令碼指定不同的識別碼。分頁會顯示最近設定的那筆狀態。使用相同的識別碼再次設定狀態時，會取代整筆狀態。清除該識別碼對應的狀態後，如果還有其他狀態，分頁會顯示其中最近設定的一筆。

在下列範例中，指令碼會回報進度、顯示失敗訊息，然後清除自己的狀態。

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

色調可以是 `neutral`、`success`、`warning` 或 `error`。省略 `--progress` 會移除該筆狀態中的百分比。每筆狀態都會保留，直到您取代或清除該筆狀態、分頁關閉，或該分頁所屬的 Worker 停止執行為止。

若要[在自己的技能中顯示里程碑](/docs/cli/agent-skills/#show-milestones-in-your-own-skills)，請使用 `leapmux guide tab-status` 將內建指南提供給代理程式。

傳送通知至每個開啟的 LeapMux 視窗。如果您已啟用 **Desktop notifications**，在視窗隱藏時也會收到桌面通知：

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

如果 LeapMux 能辨識出傳送通知的代理程式分頁或終端機分頁，按一下通知上的按鈕即可開啟該分頁。若要開啟其他分頁或工作空間，請使用 `--tab <tab>` 或 `--workspace <workspace>`。

使用 `leapmux tab reveal <tab>`，即可在每個開啟的視窗中切換至該分頁。

若要提供報告或檔案給使用者，請發布 [artifact](/docs/workspace/artifacts/)。

## 如果發生問題 {#if-something-goes-wrong}

- **Shell 找不到 `leapmux`：**\ 該機器執行的是 `.AppImage`，或您的 shell 設定檔取代了 `PATH`。在第二種情況下，請執行 `"$LEAPMUX_CONTROL_CLI"`，其中包含命令的完整路徑。
- **先執行的是另一個 `leapmux`：**\ 這不是問題。如果您的 shell 設定檔將另一個版本放在 `PATH` 的最前面，該程式會將命令轉交給分頁的版本。若要停止此行為，請設定 `LEAPMUX_NO_CONTROL_HANDOFF=1`。
- **「no Hub selected」：**\ 該命令需要[您自己的登入資訊](#what-a-tab-cannot-do)。
- **「not allowed for delegation tokens」：**\ 分頁共用的認證資訊不允許使用此命令。請在 LeapMux 以外的 shell 中執行，或在應用程式中操作。

## 相關頁面 {#related}

- [等待代理程式、終端機與事件](/docs/cli/waits-and-events/)：讓指令碼或代理程式等待其他代理程式。
- [讓代理程式使用瀏覽器](/docs/cli/agent-browser/)：從分頁開啟並檢查頁面。
- [開啟分頁](/docs/workspace/open-a-tab/#open-a-child-tab)：應用程式中的父分頁與子分頁。
