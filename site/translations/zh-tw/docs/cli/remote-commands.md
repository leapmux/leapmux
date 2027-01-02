---
title: "在另一台機器上執行命令"
description: "在另一台機器上執行程式並取得輸出與結束代碼、與該機器互相複製檔案，以及使用只能透過 SSH 連線的機器。"
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

您可以從單一 shell 在每台機器上執行程式。本頁的命令不需要開放連接埠，也不需要登入另一台機器，因為這些命令使用與應用程式相同的加密連線。為您執行代理程式的機器稱為 Worker。

範例使用名稱為 `build-box` 的 Worker。`leapmux worker list` 會輸出您的 Worker 名稱。

## 執行程式 {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

程式執行期間，您會看到其輸出。程式結束時，`leapmux worker exec` 會以相同的結束代碼結束，因此測試失敗時，指令碼也會失敗。

- 將 `leapmux` 的所有旗標放在 `--` 之前。其後的所有內容都是程式及其引數。可以省略 Worker 名稱，以使用預設的 Worker。
- `--dir` 接受 Worker 上的完整路徑，或是加上引號並以 `~/` 開頭的路徑，讓 Worker 自行展開（`--dir '~/app'`）。如果未指定，程式會從您在該機器上的家目錄啟動。
- `--timeout 20m` 會在 20 分鐘後停止程式，命令則以結束代碼 6 結束。如果未指定，就沒有時間限制。最大值為 24 小時。
- `--env NAME=value` 會設定變數，`--stdin` 會將您的標準輸入傳送給程式。

LeapMux 會直接啟動程式，而不透過 shell。若要使用 `&&`、管線或 `*`，請傳入 `--shell`（或 `--shell=<shell>`），並在 `--` 之後提供單一命令字串。如果 Worker 找不到 `npm` 之類的程式，請直接啟動登入 shell（例如 `bash -lc`），以讀取您帳號的 shell 設定檔：

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

引號以外的 `<` 與 `>` 由您自己的 shell 處理。下列命令會將本機檔案 `data` 傳送至 Worker，並將結果寫入您電腦上的 `data.gz`：

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

程式沒有終端機，因此無法向您提問。對於需要終端機的程式，請使用 `leapmux worker shell name:build-box` 開啟 shell，或開啟[終端機分頁](/docs/workspace/terminals/)。

### 區分程式失敗與連線失敗 {#tell-a-failed-program-from-a-failed-connection}

程式結束時傳回的數字，可能與 `leapmux` 用於自身錯誤的數字相同。例如，7 也表示 Worker 無法使用。如果指令碼必須區分兩者，請儲存報告：

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

該檔案不得事先存在。執行之後，檔案會包含 `data`（內含程式的結束代碼），或包含 `error`（內含 LeapMux 無法執行程式的原因）。

使用 `--json` 時，命令會輸出多筆記錄。程式的輸出採用 base64 格式，最後一筆記錄的 `.data.exit_code` 則包含結束代碼。在此情況下，只要程式失敗，命令本身都會以結束代碼 1 結束。

## 複製檔案 {#copy-files}

先指定來源，再指定確切的目的地。Worker 上的路徑必須是完整路徑：

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| 旗標 | 作用 |
| --- | --- |
| `-r` | 複製資料夾。目的地不得事先存在。 |
| `--mkdir` | 建立目的地上層缺少的資料夾 |
| `--overwrite` | 取代一個已存在的檔案。如果未指定，命令會以結束代碼 5 結束。 |
| `--dry-run` | 檢查兩個路徑，但不複製任何內容。此旗標會讀取完整的來源以確認大小。 |

- 一次複製最多可以包含 2 GiB 以及 100,000 個檔案與資料夾。兩台機器都需要可用空間來存放暫時的副本。
- LeapMux 不會複製符號連結。如果資料夾包含符號連結，命令就會失敗。
- 使用 `-` 取代本機路徑，即可從標準輸入讀取，或寫入標準輸出。
- 若複製時間超過幾秒，會在標準錯誤輸出進度。傳入 `-q` 即可隱藏。

若要複製原始碼，使用 `git push` 與 `git fetch` 通常比較簡單。

## 透過 SSH 使用機器 {#use-a-machine-over-ssh}

如果您可以使用 `ssh` 連線至某台機器，即使該機器從未執行過 LeapMux，也可以在相同的命令中使用。請將 `gpu-box` 替換為 SSH 設定中的主機，或 `user@host`：

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

第一次使用時，LeapMux 會將自己的程式複製到該機器。若要了解支援哪些系統，請參閱[透過 SSH 新增機器](/docs/machines/ssh-hosts/)。

- 接受 `--worker` 的命令也接受 `--worker ssh:gpu-box`。
- 若要在每個命令中使用該機器，請設定 `LEAPMUX_SSH=gpu-box`，或執行 `leapmux context use --ssh gpu-box`。命令中的 `--worker` 優先。
- 在指令碼中，SSH 無法詢問您如何處理未知的主機金鑰。請檢查金鑰，並儲存一次：`leapmux ssh trust gpu-box`。使用 `--yes` 時，命令不會詢問。
- 如果您的 Hub 需要登入，在第一次連線至某台機器時，LeapMux 可能會要求您[證明身分](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。指令碼無法證明身分，因此請在執行指令碼之前，先連線至該機器一次。

### SSH 連線的起點 {#where-the-ssh-connection-starts}

| 您的情況 | 執行 `ssh` 的位置 |
| --- | --- |
| 您的其中一個 Worker 可以執行 `ssh`，例如 Solo 模式中您自己的電腦 | 該 Worker。如果有多個，請以 `--via-worker` 選取其中一個。 |
| 您使用 Hub，但目前沒有符合條件的 Worker 在線上 | 您輸入命令的電腦，直到命令結束為止 |
| 您完全不使用 Hub | 您輸入命令的電腦，直到命令結束為止 |
| 您在 LeapMux 的分頁中 | 命令不會建立連線，只能使用已連線的機器。 |

由您輸入命令的電腦執行 `ssh` 時，每個命令都會重新連線。若要讓機器保持連線，請在另一個終端機視窗中執行 `leapmux ssh bridge gpu-box`。如果機器本身可以連線至 Hub，`leapmux ssh connect gpu-box` 可以連接該機器，而不需要保持視窗開啟。

### 不使用 Hub {#without-a-hub}

如果您從未登入 Hub，而且您的電腦上沒有執行 LeapMux，`--ssh` 仍可使用。命令會為這一次執行啟動一個暫時的私人 LeapMux。結束時，命令會刪除其放置在另一台機器上的所有內容，但 LeapMux 的程式除外。

在此情況下，可以使用下列命令：

- `worker exec`、`worker shell`、`worker ping` 與 `worker info`
- `file list`、`read`、`search`、`put` 與 `get`
- `git` 與 `worktree`，但快照及其檢查除外
- `tunnel`、`usage`、`terminal shells` 與 `skill list`
- `agent open --wait`、`terminal open --wait`、`agent providers` 與 `agent sessions`

其他命令需要持續執行的 LeapMux，例如 `tree`、`workspace`、`tab`，或未使用 `--wait` 的 `agent open`。請先使用 `leapmux up` 啟動 LeapMux。

## 如果發生問題 {#if-something-goes-wrong}

- **連線在 `worker exec` 執行期間中斷：**\ Worker 會立即停止程式，且您無法得知程式是否已完成。再次執行會變更內容的命令之前，請先查看該機器。
- **程式在命令結束或按下 `Ctrl+C` 後仍繼續執行：**\ LeapMux 會停止該程式及其啟動的程式。在 macOS 與 Linux 上，自行脫離原處理程序的程式（例如背景服務）可能會繼續執行。請勿以這種方式啟動服務。
- **複製結束但沒有結果：**\ 重複執行命令之前，請先查看目的地。
- **`--ssh` 因您的 Hub 沒有回應而失敗：**\ 登入之後，命令一律會使用該 Hub。若要讓單一命令[不使用 Hub](#without-a-hub)，請將 `LEAPMUX_CONTROL_CONFIG_DIR` 設定為新的空資料夾。
- **SSH 不認得機器的金鑰，或金鑰已變更：**\ 請參閱[透過 SSH 新增機器](/docs/machines/ssh-hosts/)。

## 相關頁面 {#related}

- [合併前驗證平行工作](/docs/guides/verify-parallel-work/)：在另一台機器上，對整合後的變更執行測試。
- [存取另一台機器上的服務](/docs/machines/tunnels/)：使用遠端機器的連接埠。
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) 與 [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put)：所有旗標。
