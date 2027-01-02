---
title: "チェックと条件"
description: "オートメーションのチェックコマンドとOnly if条件の書き方を説明します。終了コード、シェル、YAMLの書式、出力の上限、検証済みの使用例を掲載しています。"
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

**チェック**は、一定間隔でシステムの状態を調べ、問題を見つけたときに実行を開始します。**Only if**条件は、スケジュールまたはチェックによる各実行の前に実行され、実行を開始してよいかどうかを判定します。このページでは、終了コード、シェル、上限、検証済みのコマンド例を説明します。

## 終了コードの比較 {#exit-codes-side-by-side}

チェックと**Only if**条件では、終了コード`0`の意味が逆になります。

| 終了コード | チェック（`check`） | 条件（`only_if`） |
| --- | --- | --- |
| `0` | 対応不要。実行は開始されません。 | 条件を満たしています。実行が開始されます。 |
| `1` | 問題を検出。実行が開始されます。 | 条件を満たしていません。実行は開始されません。 |
| `2`〜`125` | 問題を検出。実行が開始されます。 | エラー。実行は開始されず、オートメーションを一時停止せずにLeapMuxが通知します。 |
| `126`以上 | エラー。3回連続でエラーになると通知されますが、チェックの間隔は維持されます。 | エラー。実行は開始されず、オートメーションを一時停止せずにLeapMuxが通知します。 |

チェックでは、通信障害やサインイン切れが起きた場合、`1`ではなく`126`で終了してください。これにより、チェック間隔ごとにエージェントを起動する代わりにその実行がスキップされ、3回連続でエラーになると**Tabs That Need You**に通知が表示されます。**Only if**条件では、エラーを「対応不要」と誤認させないため、エラー時に`2`で終了してください。この場合、オートメーションを一時停止せずにすぐ通知が表示されます。

チェックから開始された実行が動作している間、LeapMuxはそのチェックを間隔どおりに実行せず待機させ、実行の終了後30分待ってから再確認します。チェックとほかのイベントや共有フォルダーとの関係については、「[重なる実行](/docs/automations/runs/#overlapping-runs)」を参照してください。

## LeapMuxによるコマンドの実行方法 {#how-leapmux-runs-commands}

LeapMuxは、各チェックと条件を、承認リクエストなしでユーザーのOSアカウントを使ってWorker上で直接実行します。

- **シェル環境:** LeapMuxはログインシェルの環境（`PATH`やエクスポートされた環境変数を含む）を読み込んだあと、対話型プロファイルを読み込まないクリーンなシェルでコマンドを実行します。そのため、`~/.bashrc`や`~/.zshrc`のエイリアスや関数はチェック内では使えません。`PATH`にあるプログラム名か、その絶対パスを指定してください。
- **存在しないプログラム:** `sh`、`bash`、`zsh`、`fish`、PowerShellは、プログラムが見つからないときに`127`で終了し、LeapMuxはこれをエラーとして扱います。`tcsh`、`csh`、`nu`、`xonsh`、`elvish`は存在しないプログラムを終了コード`1`または`2`で隠すため、チェックでは問題として扱われます。**Only if**では、`tcsh`、`csh`、`nu`、`xonsh`は存在しないプログラムやエラーも終了コード`1`で隠すため、「実行しない」結果として扱われます。最初に**Test Check**、**Test Condition**、または`leapmux automation test`でコマンドをテストしてください。
- **パイプ:** パイプ（`a | b`）では、最後のプログラムの終了コードだけが返ります。別のコマンドに直接パイプするのではなく、`|| exit 126`（**Only if**では`|| exit 2`）を付けてプログラムの出力を変数に保存してください。
- **シェルの構文:** `nu`、`elvish`、Windows PowerShell 5では、`&&`と`||`が使えません。PowerShellでは、実行を開始しない場合に`exit 1`で終了してください。
- **条件の実行頻度:** **Only if**条件は各実行の前に評価されるため、チェックイベントではチェック間隔ごとに実行されることがあります。**Run Now**は条件を確認しません。

### YAMLでは`|`を使ってコマンドを書く {#write-commands-in-yaml-with-}

オートメーションのYAMLファイルでは、チェックや条件をリテラルブロックスカラー（`check: |`や`only_if: |`）の後ろに記述してください。

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

リテラルブロックを使うと、引用符、コロン、`#`文字、改行がそのまま保持されます。`|`を付けないと、YAMLがコロンをマッピング、`#`をコメントとして解釈するため、シェルコマンドが気付かないうちに壊れたり、ファイルが拒否されたりします。

### チェックからエージェントに渡される内容 {#what-the-agent-receives-from-a-check}

チェックによってエージェントが起動すると、LeapMuxはチェックの標準出力と標準エラー出力をまとめ、データとしてマークしたうえでエージェントに渡します。ターミナルでコマンドを実行する場合、チェックの出力はコマンドに渡されません。

- 出力の多いコマンドでコンテキストが埋まらないよう、LeapMuxは出力を4,096バイト（4 KB）で切り詰めます。
- ステータスコード、マウントポイント、実行URLなど、エージェントが必要とする事実だけを出力してください。
- **第三者が書いたテキスト（Issueの本文、プルリクエストのコメント、信頼できないHTTPレスポンスの本文など）は、チェックから絶対に出力しないでください。** チェックの出力をデータとしてマークしても、埋め込まれた指示がエージェントに影響するのを防ぐことはできません。詳しくは、「[信頼モデル](/docs/security/trust-model/#content-that-you-did-not-write)」を参照してください。

## 検証済みの使用例 {#tested-examples}

以下のPOSIXコマンドは`sh`、`bash`、`zsh -f`で、Fishコマンドは`fish`で動作確認済みです。PowerShellの例はPowerShell 7向けです（Windows PowerShell 5には`-SkipHttpErrorCheck`がありません）。

### Only if: オープン中のDependabotのプルリクエスト {#only-if-open-dependabot-pull-requests}

Dependabotのプルリクエストが1件以上オープンなら`0`、0件なら`1`、`gh`が失敗した場合はエラーを隠さないよう`2`で終了します。

```sh
# sh、bash、zsh。1行目が2で終了するため、ghのエラーはそのままエラーになります。
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Check: 200を返す必要があるWebエンドポイント {#check-a-web-endpoint-that-must-answer-200}

通信エラー（`exit 126`）と、200以外のHTTPレスポンス（`exit 1`）を区別します。

```sh
# sh、bash、zsh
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

### Check: Workerのディスク使用率 {#check-disk-usage-on-the-worker}

```sh
# sh、bash、zsh、fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Check: `main`で失敗したCI {#check-failed-ci-on-main}

Worker上の通常の`gh`のサインインを使用します。CIがまだ実行中の場合や、このオートメーションが作成したオープンなプルリクエスト（`automation/ci-*`）がすでにレビュー待ちの場合は`0`で終了し、`gh`が失敗した場合は`126`で終了します。

```sh
# sh、bash、zsh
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

## 関連ページ {#related}

- [オートメーションを作成する](/docs/automations/create-an-automation/): イベント、ランダムな遅延、条件を組み合わせます。
- [実行、クリーンアップ、エージェントによる変更](/docs/automations/runs/): 重なる実行の動作と、連続した失敗や未解決の実行によってオートメーションやチェックイベントが一時停止する条件を確認します。
- [信頼モデル](/docs/security/trust-model/): チェックコマンドとチェック出力に関するセキュリティ上の制約を確認します。
