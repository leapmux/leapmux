---
title: "エージェント、ターミナル、イベントを待つ"
description: "エージェントが返信した、質問した、または作業を終えたとき、ターミナルのコマンドが終了したとき、ワークスペースで何らかのイベントが発生したときに、スクリプトを続行する方法を説明します。"
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

スクリプトでは、エージェントの返信、ビルドの終了、質問などを待つ場面がよくあります。このページのコマンドを使うと、`sleep`のループなしで待てます。何かが起きると、LeapMuxがコマンドに知らせるためです。

| 待つ対象 | 使うもの |
| --- | --- |
| 1つのメッセージへの返信 | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| 同時に作業する複数のエージェント | [`leapmux agent wait`](#wait-for-several-agents) |
| ターミナルタブのプログラム | [`leapmux terminal wait`](#wait-for-a-terminal) |
| ターミナルを使わないプログラムと、その終了コード | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| 自分のワークスペースで発生する任意のイベント | [`leapmux events`](#follow-events) |

例は、LeapMuxのタブの中で実行することを前提としています。自分のターミナルで実行する場合は、先に[新しいタブを開く場所を指定](/docs/cli/cli-guide/#where-a-new-tab-opens)してください。`npm test`は、プロジェクトのコマンドに置き換えてください。

## エージェントに依頼して返信を待つ {#ask-an-agent-and-wait-for-the-reply}

1. エージェントを起動し、そのIDを保存します。

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. メッセージを送り、待ちます。

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

メッセージを送った時点でエージェントがすでに作業中の場合、メッセージは実行中のターンが終わるまでキューで待機します。コマンドは、エージェントの最後の返信を出力します。`--all`を付けると、すべての返信を出力します。`--timeout`は必ず指定してください。指定しないと、コマンドは無期限に待ちます。

スクリプトは、終了コードから何が起きたかを判断できます。

| 終了コード | 起きたこと | 対処 |
| --- | --- | --- |
| 0 | エージェントがターンを終了し、返信が標準出力に出力されました。 | 続行します。 |
| 5 | エージェントがすでに回答を待っていたため、コマンドはメッセージを送りませんでした。 | エージェントに回答し、メッセージをもう一度送ります。 |
| 6 | 制限時間が過ぎたか、エージェントが質問しているか、ターンが失敗しました。 | メッセージをもう一度送らないでください。`leapmux agent requests "$A"`と`leapmux agent messages "$A"`を確認します。 |

`leapmux agent open --wait "Run npm test."`は、両方の手順を1つのコマンドで行います。`-q`を付けると、待機が終わった後に、返信ではなくエージェントのIDを出力します。

### 返信をJSONで受け取る {#get-the-reply-as-json}

自由形式のテキストは、スクリプトでは確実に処理できません。[JSON Schema](https://json-schema.org/)を渡すと、コマンドはスキーマに一致する返信だけを受け入れます。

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

返信がスキーマに一致しない場合、コマンドはエラーをエージェントに送り、新しい返信を待ちます。これを最大2回繰り返します。`--schema-retries`を使うと、この回数を最大10回まで変更できます。一致する返信がない場合、コマンドは6で終了します。

`$LEAPMUX_DIR`は、LeapMuxが各タブで設定する、[このようなファイルのためのフォルダー](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir)です。

## 複数のエージェントを待つ {#wait-for-several-agents}

エージェントを起動してそれぞれにタスクを渡し、対応が必要になった最初のエージェントを待ちます。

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

`true`と表示された各行の**REASON**を確認してください。

- **`idle`:** エージェントは作業を終了しました。`leapmux agent messages <agent>`で返信を読み、次に待つときはこのエージェントを除外します。
- **`request`または`waiting_for_user`:** エージェントがユーザーの回答を求めています。`leapmux agent requests <agent>`で内容を表示します。`leapmux agent approve`、`leapmux agent deny`、`leapmux agent answer`のいずれかで回答し、もう一度待ちます。回答しない限り、もう一度待っても、同じリクエストが原因ですぐに終了します。

`--any`を指定しない場合、コマンドは、すべてのエージェントがこれらの状態のいずれかになるまで待ちます。1つの状態だけを待つには、`--until idle`のように`--until`を追加します。状態の一覧は、[`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait)にあります。

エージェントタブでは、`leapmux agent wait children`は、そのエージェントが起動したすべてのエージェントを待ちます。エージェントは、自分自身を待てません。

## ターミナルを待つ {#wait-for-a-terminal}

プログラムの様子を見たい場合、またはプログラムが画面を必要とする場合は、ターミナルタブを使います。先にターミナルタブを開いてください。

```sh
T=$(leapmux terminal open -q)
```

以下の待機コマンドは、いずれも、`--timeout`の時間が先に過ぎると6で終了します。

### 特定の行が出力されるまで待つ {#wait-for-a-line-of-text}

次のコマンドは、開発サーバーを起動し、`Local:`を含む行が出力されると終了します。サーバーは動作し続けます。

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

待機の対象は、コマンドの後に続く出力だけです。ターミナルにすでに表示されていたテキストと、コマンドライン自体は対象になりません。そのため、同じコマンドをもう一度実行したり、`echo DONE`のような同じ目印を各コマンドの最後に付けたりできます。`--regex`には、`'^Local:'`のようなパターンを指定できます。

ターミナルで別のプログラムがまだ動作している場合は、その出力も対象になります。

ターミナルにすでに表示されているテキストも対象にするには、`leapmux terminal wait "$T" --text 'Local:'`を使います。

### プログラムの終了を待つ {#wait-for-the-end-of-a-program}

コマンドの最後に`exit`を置き、シェルを終了させる必要があります。待機が終わると、プログラムの終了コードが出力されます。

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

シェルが終了した場合、`terminal wait`自体の終了コードは、テストが失敗したときも0です。そのため、スクリプトでは必ず`$CODE`を確認する必要があります。タブが不要な場合は、[`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program)を使ってください。このコマンドは、プログラムの終了コードを返します。

### 画面が変わるまで待つ {#wait-until-the-screen-changes}

1文字のキー入力で操作するプログラムには、この方法を使います。次の例は`h`を入力します。多くの開発サーバーでは、これでヘルプが表示されます。オフセットを指定すると、待機を開始する前の出力も見逃しません。

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## イベントを監視する {#follow-events}

`leapmux events`は、タブが開いた、エージェントがターンを終了した、エージェントが質問した、ターミナルのプログラムが終了したなど、発生したイベントを1行に1つずつ出力します。`Ctrl+C`を押すまで動作します。

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind`は、イベントの名前、または`agent`、`terminal`、`automation`（`automation.created`、`automation.run_started`、`automation.run_ended`、`automation.check_failed`、`automation.condition_failed`）などのグループで、イベントを選択します。すべてのイベントの一覧は、[`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events)にあります。
- `--workspace`は、イベントを1つのワークスペースに限定します。アーカイブしたワークスペースも指定できます。`--tab`は、イベントを1つのタブに限定します。
- `--limit 1`は、`--kind`で選択した最初のイベントの後にコマンドを終了します。`--timeout`は、指定した時間が過ぎるとコマンドを終了します。
- `--json`は、イベントごとに1行のJSONを出力します。フィールドは、`.data.kind`、`.data.tab_id`、`.data.summary`のように`.data`の中にあります。
- `stream.ready`や`stream.gap`のような名前のイベントは、接続自体の状態を報告します。`--kind`を指定すると、これらは標準エラーに出力されるため、スクリプトは選択したイベントだけを読み取れます。

`leapmux events`が表示するのは変化だけです。現在の状態を確認するには、`leapmux tree`または`leapmux agent list`を使ってください。

### 中断した後に続ける {#continue-after-an-interruption}

`--checkpoint`を指定すると、コマンドは現在の位置をファイルに保存します。同じファイルと同じ`--kind`を指定して次に実行すると、その位置から始まり、その間に発生したイベントを出力します。

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- `--snapshot`を追加すると、見逃したイベントを出力してから終了します。決まった時刻に実行するスクリプトに便利です。
- LeapMuxは、エージェントとターミナルのイベントを7日間、タブごとに最大4,096件保持します。スクリプトがそれより長く停止すると、イベントが失われることがあります。その場合、コマンドは`stream.gap`を報告します。
- コマンドが位置を保存している間にスクリプトが停止すると、同じイベントが2回届くことがあります。その場合、フィールド`journal_id`、`tab_stream_id`、`sequence`の値は両方で同じです。

## コマンドを安全に再実行する {#repeat-a-command-safely}

コマンドの実行中に接続が切れると、メッセージがエージェントに届いたかどうかはわかりません。`--request-id`を指定しておくと、同じコマンドをもう一度実行できます。LeapMuxは最初の実行の結果を返し、二重に送ることはありません。

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

この方法は、`agent send`、`agent open`、`agent fork`、`terminal run`で使えます。次の3つの規則に従ってください。

- 新しいメッセージごとに、新しいIDを使ってください。同じIDを別のテキストで使うと、`conflict`で失敗します。
- コマンドが終了コード7で失敗した場合は、もう一度実行してください。Hubまたはマシンを利用できなかったため、次は成功する可能性があります。
- `--at`で予約するメッセージには、`2026-12-24T09:00:00Z`のような絶対時刻を指定してください。`+10m`のような相対時刻は、実行するたびに異なる時刻になります。

`--request-id`を指定しない場合、LeapMuxがIDを決め、エラーメッセージに出力します。`leapmux agent request-status <agent> <request-id>`は、メッセージがどうなったかを表示します。

## 問題が起きた場合 {#if-something-goes-wrong}

### エージェントが起動しなかった可能性がある {#an-agent-possibly-did-not-start}

`agent open`または`agent fork`の実行中に接続が切れると、起動したかどうかを確認するためのコマンドがメッセージに表示されます。

1. メッセージに表示された`leapmux agent launch-status …`コマンドを実行します。
2. `ready`と出力された場合、エージェントは存在します。`pending`と出力された場合、エージェントはまだ起動中です。`refused`と出力された場合、エージェントは起動しておらず、出力に理由が示されます。
3. `unknown`と出力された場合、マシンはまだこのリクエストを認識していませんが、リクエストが後から届く可能性があります。メッセージに表示された再試行コマンドを実行します。このコマンドは同じリクエストIDを使うため、2つ目のエージェントが起動することはありません。

`--file`、`--attach`、`--output-schema`、または標準入力を使った場合、メッセージに再試行コマンドは表示されません。その場合は、少し待ってから状態をもう一度確認してください。

### 待機がすぐに終了する {#the-wait-ends-at-once}

- **`leapmux agent wait`:** エージェントがすでに条件に一致しています。たとえば、まだ質問への回答を待っている場合です。
- **`leapmux terminal wait`の`--text`:** テキストがすでに画面に表示されています。新しいコマンドの出力だけを待つには、[`leapmux terminal run --wait`](#wait-for-a-line-of-text)でコマンドを実行してください。

## 関連ページ {#related}

- [タブの中で使うコマンド](/docs/cli/inside-a-tab/): ユーザーに通知したり、タブに進捗を表示したりします。
- [CLIリファレンス](/docs/reference/cli-reference/#exit-codes): すべての終了コードと対処方法を確認します。
- [CIからエージェントを実行する](/docs/guides/run-in-ci/): ジョブ全体の例を示します。
