---
title: "檢查與條件"
description: "撰寫自動化的檢查命令與 Only if 條件：結束代碼、shell、YAML 格式、輸出限制與經測試的範例。"
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

**檢查**會定期輪詢系統，並在發現問題時啟動執行。**Only if** 條件會在每次排程執行或檢查觸發的執行之前執行，並決定是否可以啟動執行。本頁說明兩者的結束代碼、shell、限制與經測試的命令。

## 結束代碼對照 {#exit-codes-side-by-side}

檢查與 **Only if** 條件對結束代碼 `0` 的意義剛好相反：

| 結束代碼 | 在檢查（`check`）中 | 在條件（`only_if`）中 |
| --- | --- | --- |
| `0` | 無須處理。不會啟動執行。 | 條件成立。啟動執行。 |
| `1` | 發現問題。啟動執行。 | 條件不成立。不會啟動執行。 |
| `2` 至 `125` | 發現問題。啟動執行。 | 錯誤。不會啟動執行，且 LeapMux 會立即提醒您，不會暫停該自動化。 |
| `126` 以上 | 錯誤。連續發生 3 次錯誤會提醒您，同時該檢查維持原定間隔。 | 錯誤。不會啟動執行，且 LeapMux 會立即提醒您，不會暫停該自動化。 |

在檢查中，遇到傳輸失敗或缺少登入狀態時，請以 `126` 而非 `1` 結束。LeapMux 便會略過此次執行，而不會在每個間隔啟動代理程式，並在連續發生 3 次錯誤後於 **Tabs That Need You** 中顯示提醒。在 **Only if** 條件中，發生錯誤時請以 `2` 結束，讓 LeapMux 立即顯示提醒而不暫停該自動化，避免將錯誤誤判為「無須處理」。

當檢查觸發的執行正在運作時，LeapMux 會暫緩該檢查，不會依原定間隔執行，並在該次執行結束後等待 30 分鐘才再次檢查。若要了解檢查如何與其他事件及共用資料夾互動，請參閱[重疊執行](/docs/automations/runs/#overlapping-runs)。

## LeapMux 如何執行命令 {#how-leapmux-runs-commands}

LeapMux 會使用您的作業系統帳號，直接在 Worker 上執行每個檢查與條件，且不會顯示核准要求。

- **Shell 環境：**\ LeapMux 會載入您登入 shell 的環境（包含 `PATH` 與匯出的變數），然後在不載入互動式設定檔的乾淨 shell 中執行命令。`~/.bashrc` 或 `~/.zshrc` 中的別名與函式在檢查中無法使用，請使用位於 `PATH` 中的程式名稱或其完整路徑。
- **缺少程式：**\ 找不到程式時，`sh`、`bash`、`zsh`、`fish` 與 PowerShell 會以 `127` 結束，LeapMux 會將此視為錯誤。`tcsh`、`csh`、`nu`、`xonsh` 與 `elvish` 會以結束代碼 `1` 或 `2` 掩蓋找不到程式的情況，在檢查中看起來像是發現問題。在 **Only if** 中，`tcsh`、`csh`、`nu` 與 `xonsh` 也會以結束代碼 `1` 掩蓋找不到程式或錯誤的情況，看起來像是「不執行」。請先使用 **Test Check**、**Test Condition** 或 `leapmux automation test` 測試命令。
- **管線：**\ 在管線（`a | b`）中，只有最後一個程式會提供結束代碼。請將程式的輸出存入變數並加上 `|| exit 126`（在 **Only if** 中則為 `|| exit 2`），不要直接將輸出透過管線導向另一個命令。
- **Shell 語法：**\ `&&` 與 `||` 在 `nu`、`elvish` 以及 Windows PowerShell 5 中無法使用。在 PowerShell 中，若不應啟動執行，請以 `exit 1` 結束。
- **條件執行頻率：**\ **Only if** 條件會在每次執行前執行，因此對於檢查事件，條件可能會在每個間隔執行一次。**Run Now** 不會檢查條件。

### 在 YAML 中使用 `|` 撰寫命令 {#write-commands-in-yaml-with-}

在自動化的 YAML 檔案中，請將檢查或條件寫在文字區塊純量（`check: |` 或 `only_if: |`）後方：

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

文字區塊會原樣保留引號、冒號、`#` 字元與換行符號。如果沒有 `|`，YAML 會將冒號解析為對應，將 `#` 解析為註解，進而在無提示的情況下破壞 shell 命令或拒絕該檔案。

### 代理程式會從檢查收到什麼 {#what-the-agent-receives-from-a-check}

當檢查觸發代理程式執行時，LeapMux 會合併檢查的標準輸出與標準錯誤，標記為資料後再傳送給代理程式。在終端機中執行的命令不會收到檢查輸出。

- LeapMux 會在 4,096 位元組（4 KB）處截斷輸出，避免冗長的命令輸出填滿脈絡。
- 只輸出代理程式需要的事實，例如狀態碼、掛載點或執行網址。
- **切勿在檢查中輸出陌生人撰寫的文字**（例如 issue 內文、pull request 評論或不受信任的 HTTP 回應主體）。將檢查輸出標記為資料，並無法阻止刻意植入的指示影響代理程式。請參閱[信任模型](/docs/security/trust-model/#content-that-you-did-not-write)。

## 經測試的範例 {#tested-examples}

下列 POSIX 命令已在 `sh`、`bash` 與 `zsh -f` 中測試，Fish 命令已在 `fish` 中測試。PowerShell 範例適用於 PowerShell 7（Windows PowerShell 5 沒有 `-SkipHttpErrorCheck`）。

### Only if：開啟中的 Dependabot pull request {#only-if-open-dependabot-pull-requests}

當至少有一個開啟中的 Dependabot pull request 時回傳 `0`，沒有時回傳 `1`，`gh` 失敗時回傳 `2`，確保絕不隱藏錯誤：

```sh
# sh、bash 與 zsh。第一行會在失敗時以 2 結束，因此 gh 的錯誤在這裡也會視為錯誤。
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### 檢查：必須回應 200 的網頁端點 {#check-a-web-endpoint-that-must-answer-200}

區分傳輸錯誤（`exit 126`）與非 200 的 HTTP 回應（`exit 1`）：

```sh
# sh、bash 與 zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### 檢查：Worker 上的磁碟使用量 {#check-disk-usage-on-the-worker}

```sh
# sh、bash、zsh 與 fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### 檢查：`main` 上失敗的 CI {#check-failed-ci-on-main}

使用 Worker 上一般的 `gh` 登入資訊。當 CI 仍在執行中，或此自動化建立的 pull request（`automation/ci-*`）已在開啟中等待審查時回傳 `0`；如果 `gh` 失敗則回傳 `126`：

```sh
# sh、bash 與 zsh
run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
open=$(gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
case $run in
  failure*|timed_out*|startup_failure*) ;;
  *) exit 0 ;;
esac
[ -z "$open" ] || exit 0
echo "CI failed on main: ${run#* }"
exit 1
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## 相關頁面 {#related}

- [建立自動化](/docs/automations/create-an-automation/)：組合事件、隨機延遲與條件。
- [執行、清理與代理程式的變更](/docs/automations/runs/)：了解重疊執行的運作方式，以及連續失敗或未解決的執行在什麼時候會暫停自動化或檢查事件。
- [信任模型](/docs/security/trust-model/)：檢查命令與檢查輸出的安全性限制。
