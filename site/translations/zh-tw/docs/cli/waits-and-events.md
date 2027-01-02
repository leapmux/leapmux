---
title: "等待代理程式、終端機與事件"
description: "當代理程式回覆、提問或完成工作，終端機命令結束，或工作空間中發生任何事件時，繼續執行指令碼。"
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

指令碼經常需要等待：等待代理程式的回覆、建置結束，或代理程式的提問。本頁的命令不需要 `sleep` 迴圈就能等待，因為 LeapMux 會在事件發生時通知命令。

| 等待的對象 | 使用的命令 |
| --- | --- |
| 單一訊息的回覆 | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| 同時工作的多個代理程式 | [`leapmux agent wait`](#wait-for-several-agents) |
| 終端機分頁中的程式 | [`leapmux terminal wait`](#wait-for-a-terminal) |
| 不使用終端機的程式及其結束代碼 | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| 您的工作空間中的任何事件 | [`leapmux events`](#follow-events) |

範例都是在 LeapMux 的分頁中執行。在您自己的終端機中，請先[選擇新分頁的開啟位置](/docs/cli/cli-guide/#where-a-new-tab-opens)。請將 `npm test` 替換為您專案的命令。

## 詢問代理程式並等待回覆 {#ask-an-agent-and-wait-for-the-reply}

1. 啟動代理程式，並保留其 ID：

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. 傳送訊息並等待：

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

如果傳送訊息時代理程式已在工作，訊息會在佇列中等待，直到執行中的回合結束。命令會輸出代理程式的最後一則回覆。使用 `--all` 時，會輸出每一則回覆。請務必指定 `--timeout`，否則命令會無限期等待。

結束代碼會告訴指令碼發生了什麼情況：

| 結束代碼 | 發生的情況 | 處理方式 |
| --- | --- | --- |
| 0 | 代理程式已完成回合，回覆已寫入標準輸出。 | 繼續執行。 |
| 5 | 代理程式已經在等待回應，因此命令沒有傳送您的訊息。 | 回應代理程式，然後再次傳送訊息。 |
| 6 | 已逾時、代理程式向您提問，或其回合失敗。 | 請勿再次傳送訊息。查看 `leapmux agent requests "$A"` 與 `leapmux agent messages "$A"`。 |

`leapmux agent open --wait "Run npm test."` 會以一個命令完成這兩個步驟。使用 `-q` 時，會在等待結束後輸出代理程式的 ID，而不是回覆。

### 以 JSON 格式取得回覆 {#get-the-reply-as-json}

指令碼無法依賴自由格式的文字。請為命令提供 [JSON Schema](https://json-schema.org/)，命令就只會接受符合該 schema 的回覆：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

如果回覆不符合，命令會將錯誤傳送給代理程式並等待新的回覆，最多 2 次。`--schema-retries` 可以變更此次數，最多為 10 次。如果沒有任何回覆符合，命令會以結束代碼 6 結束。

`$LEAPMUX_DIR` 是[存放這類檔案的資料夾](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir)，LeapMux 會在每個分頁中設定此變數。

## 等待多個代理程式 {#wait-for-several-agents}

啟動代理程式並交付任務，然後等待第一個需要您處理的代理程式：

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

請在標示為 `true` 的每一列中查看 **REASON**：

- **`idle`：**\ 代理程式已完成。使用 `leapmux agent messages <agent>` 讀取回覆，並在下一次等待時排除該代理程式。
- **`request`** 或 **`waiting_for_user`：**\ 代理程式向您提問。使用 `leapmux agent requests <agent>` 顯示提問。使用 `leapmux agent approve`、`leapmux agent deny` 或 `leapmux agent answer` 回應，然後再次等待。在您回應之前，下一次等待會因同一個要求而立即結束。

如果未使用 `--any`，命令會等到每個代理程式都達到上述其中一種狀態為止。若只要等待某一種狀態，請加上 `--until`，例如 `--until idle`。如需這些狀態的清單，請參閱 [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait)。

在代理程式分頁中，`leapmux agent wait children` 會等待該代理程式所啟動的所有代理程式。代理程式無法等待自己。

## 等待終端機 {#wait-for-a-terminal}

如果您想觀看程式的執行情況，或程式需要終端機畫面，請使用終端機分頁。請先開啟一個：

```sh
T=$(leapmux terminal open -q)
```

如果 `--timeout` 先到期，下列各種等待都會以結束代碼 6 結束。

### 等待一行文字 {#wait-for-a-line-of-text}

下列命令會啟動開發伺服器，並在某一行包含 `Local:` 時結束。伺服器會繼續執行：

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

等待時只會檢查您的命令之後的輸出，並略過終端機先前顯示的文字，以及命令列本身。因此，您可以再次執行相同的命令，或在每個命令結尾使用相同的標記，例如 `echo DONE`。`--regex` 接受規則運算式，例如 `'^Local:'`。

如果終端機中仍有其他程式正在執行，其輸出也會列入檢查。

若也要檢查終端機已經顯示的文字，請使用 `leapmux terminal wait "$T" --text 'Local:'`。

### 等待程式結束 {#wait-for-the-end-of-a-program}

命令必須以 `exit` 結束 shell。等待結束後會輸出程式的結束代碼：

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

shell 結束時，`terminal wait` 本身的結束代碼為 0，即使測試失敗也是如此。因此，指令碼必須檢查 `$CODE`。如果不需要分頁，請使用 [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program)，此命令會傳回程式的結束代碼。

### 等待畫面變更 {#wait-until-the-screen-changes}

此方式適用於以單鍵控制的程式。下列範例會輸入 `h`，許多開發伺服器會因此顯示說明。使用位移（offset）可以確保您不會錯過等待開始之前的輸出：

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## 追蹤事件 {#follow-events}

`leapmux events` 會為發生的每件事輸出一行：分頁開啟、代理程式結束回合或提問，或終端機中的程式結束。此命令會持續執行，直到您按 `Ctrl+C` 為止。

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` 會依名稱或類別（例如 `agent`、`terminal` 或 `automation`：`automation.created`、`automation.run_started`、`automation.run_ended`、`automation.check_failed`、`automation.condition_failed`）選取事件。如需所有事件的清單，請參閱 [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events)。
- `--workspace` 會將事件限制為單一工作空間，已封存的工作空間也適用。`--tab` 則會將事件限制為單一分頁。
- `--limit 1` 會在 `--kind` 選取的第一個事件之後結束命令，`--timeout` 則會在經過一段時間後結束命令。
- `--json` 會為每個事件輸出一行 JSON。欄位位於 `.data` 中，例如 `.data.kind`、`.data.tab_id` 與 `.data.summary`。
- 名稱類似 `stream.ready` 或 `stream.gap` 的事件會回報連線本身的狀況。使用 `--kind` 時，這些事件會傳送至標準錯誤輸出，讓您的指令碼只讀取所選取的事件。

`leapmux events` 只會顯示變更。若要讀取目前的狀態，請使用 `leapmux tree` 或 `leapmux agent list`。

### 在中斷後繼續 {#continue-after-an-interruption}

使用 `--checkpoint` 時，命令會將目前的位置儲存在檔案中。下一次以相同的檔案與相同的 `--kind` 執行時，會從該位置開始，並輸出這段期間發生的事件：

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- 加上 `--snapshot`，即可輸出錯過的事件，然後結束。這對於定時執行的指令碼很有用。
- LeapMux 會將代理程式與終端機的事件保留 7 天，每個分頁最多 4,096 個。如果您的指令碼停止的時間更長，就可能遺失事件。此時命令會回報 `stream.gap`。
- 如果指令碼在命令儲存位置時停止，同一個事件可能會出現兩次。兩次的 `journal_id`、`tab_stream_id` 與 `sequence` 欄位相同。

## 安全地重複執行命令 {#repeat-a-command-safely}

如果連線在命令執行期間中斷，您無法得知代理程式是否已收到訊息。使用 `--request-id`，即可再次執行相同的命令。LeapMux 會傳回第一次執行的結果，不會重複傳送任何內容：

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

這適用於 `agent send`、`agent open`、`agent fork` 與 `terminal run`。請遵守下列 3 項規則：

- 每則新訊息都要使用新的 ID。以相同的 ID 傳送不同的文字，會因 `conflict` 而失敗。
- 命令以結束代碼 7 失敗時，請重複執行。這表示 Hub 或機器當時無法使用，再試一次可能會成功。
- 對於以 `--at` 排程的訊息，請指定絕對時間，例如 `2026-12-24T09:00:00Z`。`+10m` 之類的相對時間在每次執行時都不同。

如果未使用 `--request-id`，LeapMux 會選擇一個 ID，並顯示在錯誤訊息中。`leapmux agent request-status <agent> <request-id>` 會顯示訊息的處理結果。

## 如果發生問題 {#if-something-goes-wrong}

### 代理程式可能沒有啟動 {#an-agent-possibly-did-not-start}

如果連線在 `agent open` 或 `agent fork` 執行期間中斷，訊息會顯示用來確認啟動狀況的命令：

1. 執行訊息中的 `leapmux agent launch-status …` 命令。
2. 如果輸出 `ready`，表示代理程式已存在。如果輸出 `pending`，表示代理程式仍在啟動。如果輸出 `refused`，表示代理程式沒有啟動，且輸出會說明原因。
3. 如果輸出 `unknown`，表示該機器尚未收到任何有關此請求的資訊，但請求仍可能送達。請執行訊息中的重試命令。該命令會使用相同的請求 ID，因此不會啟動第二個代理程式。

如果您使用了 `--file`、`--attach`、`--output-schema` 或標準輸入，訊息就不會顯示重試命令。在此情況下，請稍後再次檢查狀態。

### 等待立即結束 {#the-wait-ends-at-once}

- **`leapmux agent wait`：**\ 已有代理程式符合條件。例如，某個代理程式仍在等待提問的回答。
- **`leapmux terminal wait` 的 `--text`：**\ 畫面上已經顯示該文字。若只要等待新命令的輸出，請使用 [`leapmux terminal run --wait`](#wait-for-a-line-of-text) 啟動命令。

## 相關頁面 {#related}

- [分頁內的命令](/docs/cli/inside-a-tab/)：通知使用者，並在分頁上顯示進度。
- [CLI 參考資料](/docs/reference/cli-reference/#exit-codes)：所有結束代碼與處理方式。
- [從 CI 執行代理程式](/docs/guides/run-in-ci/)：一個完整的 CI 工作（job）。
