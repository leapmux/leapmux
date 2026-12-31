---
title: "エージェントにブラウザーを使わせる"
description: "leapmux browserコマンドを使うと、エージェントやスクリプトがページを開き、テキストとして読み取り、クリックや入力を行い、結果を確認し、ユーザーにサインインを依頼できます。"
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

`leapmux browser`を使うと、エージェントやスクリプトがWebページを開き、読み取り、操作し、結果を確認できます。ページは[ブラウザータブ](/docs/workspace/browser/)に表示され、ユーザーはその様子を見られます。主な用途は、エージェントが自身の作業結果を確認することです。エージェントはページを変更し、そのページを開いて、正しく動作するかどうかを確かめます。

ブラウザーはエージェントと同じWorkerで動作します。そのため、エージェントはトンネルを使わずに、`http://localhost:<port>`の開発サーバーに接続できます。

## エージェントにページの確認を依頼する {#ask-an-agent-to-check-a-page}

LeapMuxのエージェントは、セットアップなしでブラウザーを使えます。次のようなタスクを依頼してください。

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

エージェントのタブの隣に、ブラウザータブがバックグラウンドで開きます。そのタブをクリックすると、各操作の様子を見られます。操作の記録は、タブの**Activity**の一覧に残ります。

{{< video-clip src="browser-tab-workflow" alt="エージェントがタイルを分割し、チャットの横に請求ページを開いて、請求先メールアドレスを変更するアニメーション。その後、ユーザーが操作を引き継ぎ、Saveボタンを選択してメモ付きでエージェントに送り、エージェントがページのソースを読んで、Saveを押しても何も起こらない理由を説明する様子" caption="エージェントがチャットの横にページを開いて編集します。その後、ユーザーがページの要素をエージェントに送ります。" >}}

エージェントは、[LeapMuxのスキル](/docs/cli/agent-skills/)または`leapmux guide browser`コマンドで、これらのコマンドの使い方を学びます。

## 開く、読み取る、操作する、確認する {#open-read-act-check}

次のコマンドは、LeapMuxのエージェントタブまたはターミナルタブで実行してください。`5173`は、開発サーバーのポートに置き換えてください。

1. ページを開きます。最初の`open`はブラウザータブを作成し、2回目以降は同じタブを再び使います。

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. ページをテキストとして読み取ります。`-i`を付けると、操作できる要素だけがアウトラインに含まれます。`[ref=…]`の値が、その要素のrefです。

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. 要素を操作します。`e1`のように、自分で取得したスナップショットのrefを指定します。

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   各コマンドは、その操作によって起きたこと（ページの移動、新しいページ、ダイアログ、コンソールのエラー、失敗したリクエスト）を出力します。

4. 結果を待ちます。コマンドは、ページにテキストが表示されると`0`で終了し、表示されないまま30秒たつと`6`で終了します。

   ```sh
   leapmux browser wait --text "Saved"
   ```

refは、そのページまたはフレームが別のアドレスに移動するまで有効です。移動した後に古いrefを使ったコマンドは、`4`で終了します。その場合は、新しいスナップショットを取得してください。

`click`や`fill`のように要素を操作するコマンドでは、`css=.save-bar`のようなCSSセレクターや、`120,340`のような表示中のページ上の座標も指定できます。`screenshot`、`get`、`is`、`snapshot --ref`の各コマンドで指定できるのは、refだけです。

## 必要な部分だけを読み取る {#read-only-what-you-need}

大きなページ全体のスナップショットを取得すると、エージェントは多くのトークンを消費します。次のコマンドを使うと、出力を減らせます。

- `leapmux browser find "Save"`は、一致する要素とそのrefを出力します。
- `leapmux browser snapshot --ref e12 --depth 3`は、ページの一部分を出力します。
- `leapmux browser get text e12`は、1つの要素のテキストを出力します。

複数の操作を1回の呼び出しで送るには、1行に1つずつ書いて`run`に渡します。最初に失敗した行で、実行は停止します。

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## 結果を確認する {#check-the-result}

- `leapmux browser screenshot`は、画像を`.leapmux/tmp/browser/`の下に保存し、そのパスを出力します。エージェントは、自分の画像ツールでその画像を開きます。
- `leapmux browser console`と`leapmux browser network --failed`は、メッセージと失敗したリクエストのうち、まだ読み取っていないものを出力します。
- `leapmux browser screenshot --publish --title "Settings"`は、画像を[アーティファクト](/docs/workspace/artifacts/)として公開します。ユーザーは、その画像をチャットで見られます。
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish`は、各サイズの画像を1つのレポートにまとめて公開します。
- `leapmux browser report --publish`は、スクリーンショット、コンソールのメッセージ、リクエスト、操作の記録を1つのレポートにまとめて公開します。

## ユーザーに操作を頼む {#ask-the-user-for-help}

{{< callout type="warning" >}}
**エージェントは、ユーザーが行ったサインインの内容を読み取れます。**\ `leapmux browser network show <request-id> --bodies`は、ページが送信したデータを保存します。ユーザーが操作している間にページが送信したリクエストも対象です。サインインのリクエストにはパスワードが含まれることがあり、リクエストのアドレスに含まれることもあります。`network show`が隠すのは、`Cookie`、`Set-Cookie`、`Authorization`、`Proxy-Authorization`の各ヘッダーの値だけです。スナップショットは、パスワード欄の内容を隠します。ただし、ページがその内容をテキストとして表示すると、隠されなくなります。これらは事故を防ぐ仕組みであり、エージェントによるアクセスを防ぐものではありません。ユーザーがタブの操作を返した後は、`eval`とCDPのエンドポイントで、ページとそのセッションを読み取れます。
{{< /callout >}}

エージェントは、サインイン、CAPTCHA、支払いのために、ブラウザータブの操作をユーザーに渡せます。

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

ユーザーには通知が届き、ブラウザータブにメッセージが表示されます。ユーザーが**Hand Back**をクリックすると、コマンドは終了します。応答がない場合、コマンドは2分後に`6`で終了し、タブの操作権は引き続きユーザーに残ります。もう一度待つには、次のコマンドを使ってください。

```sh
leapmux browser wait --agent-control --timeout 2m
```

ユーザーがタブを操作している間、ページを操作するコマンドは`5`（`browser_refused`）で終了します。ページを読み取るだけのコマンド、スクリーンショットを撮るコマンド、タブを録画するコマンドは、その間も使えます。

## ユーザーが選択した要素を読み取る {#read-an-element-that-the-user-picked}

ユーザーは、[要素を指定して](/docs/workspace/browser/#ask-about-an-element)エージェントに送れます。メッセージには、ユーザーのメモと`leapmux-browser-pick`ブロックが含まれます。このブロックには、ブラウザータブ、ページ、refが記載されます。LeapMuxがソースの行を見つけた場合は、その行も記載されます。LeapMuxが正しいページでrefを見つけられるように、ブロックにあるタブとページを指定してください。

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops`は、選択された要素のうち、まだ読み取っていないものを出力し、その画像を保存します。

## 使用するブラウザータブを選ぶ {#choose-the-browser-tab}

- **デフォルト:** コマンドは、エージェントが開いたブラウザータブと、ユーザーが**To:**\ でエージェントに割り当てたブラウザータブのうち、最も新しいものを使います。そのようなタブがない場合、タブを必要とするコマンドは`4`で終了します。タブを作成するのは`open`だけです。
- **2つ目のタブ:** `leapmux browser open --new <url>`は、別のブラウザータブを開きます。サブエージェントは、親エージェントのデフォルトのタブを共有します。専用のタブが必要な場合、サブエージェントは`--new`でタブを開きます。それ以降は、両方のエージェントが`--tab`を指定します。
- **特定のタブ:** `--tab <tab>`を追加します。`leapmux browser list`は、そのWorkerにあるユーザーのすべてのブラウザータブのIDを出力します。
- **別の場所:** `open --tile <tile>`は、指定したタイルの中にタブを作成します。`open --after <tab>`は、指定したタブの後にタブを作成します。`open --focus`は、タブを前面に表示します。
- **別のマシン:** `open --worker <worker>`は、別のWorkerでブラウザーを実行します。`open --network <worker>`は、ブラウザーを元のWorkerで実行したまま、別のWorkerのネットワークを使います。この場合、`localhost`はその別のマシンを指します。
- **永続プロファイル:** `open --profile <profile>`は、そのWorker上の名前付きプロファイルを使ってタブを開き、ブラウザーの停止や再起動の後もCookieとストレージを保持します。プロファイルの管理には、`leapmux browser profile list`、`create`、`rename`、`delete`を使います。1つのプロファイルを使えるのは一度に1つのタブだけです。プロファイルを使うタブをエージェントが閲覧・操作できるのは、ユーザーがタブの操作権をエージェントに渡している間だけです。
- **閉じる:** `leapmux browser close`は、デフォルトのタブを閉じます。エージェントを閉じても、ブラウザータブは開いたままです。

## ファイルをアップロード・ダウンロードする {#upload-and-download-files}

`leapmux browser upload <ref> <path>`は、ファイルをページに渡します。エージェントはブラウザーと同じWorkerで動作している必要があり、ファイルはエージェントのタブの作業ディレクトリにある必要があります。1つのファイルのサイズは最大64 MiBです。1回のコマンドで渡せるファイルは、最大32個、合計で最大128 MiBです。

`leapmux browser downloads`は、ページがダウンロードしたファイルの一覧を表示します。`leapmux browser downloads --save <id>`は、その1つを`.leapmux/tmp/browser/`の下にコピーし、パスを出力します。Workerは、ブラウザータブが閉じるまで、ダウンロードしたファイルを保持します。

## Playwrightを接続する {#connect-playwright}

テストランナーは、Chrome DevTools Protocol（CDP）を使って、同じブラウザータブを操作できます。タブの操作権がエージェントにある状態で、WebSocketのURLを取得してください。

```sh
leapmux browser cdp -q
```

同じマシンのプログラムから、このURLを使います。

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

このURLは認証情報です。ログやファイルに残さないでください。新しい接続を受け付けるのは、1時間だけです。ユーザーが操作を引き継ぐか、ワークスペースをアーカイブするか、タブを閉じると、URLは使えなくなります。新しいURLを取得するには、コマンドをもう一度実行してください。

## LeapMuxのタブの外で使う {#use-it-outside-a-leapmux-tab}

タブの外では、`leapmux browser`は[CLIのサインイン](/docs/cli/cli-guide/)を使い、ユーザー本人として動作します。次の3つの点が異なります。

- `--tab`でタブを指定します。タブを作成するには、`open`に`--after`または`--tile`を付けます。
- ページを操作するには、先にアプリでタブの操作を引き継ぎます。ページの読み取りは、いつでもできます。
- `leapmux browser window show --tab <tab>`は、タブの外でだけ使えます。このコマンドは、Macの画面のウィンドウにページを表示します。

接続済みアプリまたはトークンがページを読み取るには`browser:read`の権限が必要で、ページを操作するには`browser:write`の権限が必要です。アップロードには`file:read`も必要です。`--network`を指定したタブには`tunnel:open`も必要です。

## 上限と安全性 {#limits-and-safety}

| 上限 | デフォルト | 最大値 |
| --- | --- | --- |
| スナップショットの長さ（`--max-chars`） | 20,000文字 | 100,000文字 |
| `find`の結果の数（`--limit`） | 20 | 100 |
| `wait`の時間（`--timeout`） | 30秒 | 2分 |
| `network show --bodies`が保存するボディ（`--max-body-bytes`） | 64 KiB | 4 MiB |
| スクリーンショットの幅（`--max-width`） | 1,568ピクセル | |
| 1つのページが保持するコンソールのメッセージの数 | | 500 |
| 1つのページが保持するリクエストの数 | | 1,000 |
| 1つのブラウザータブで開けるページの数 | | 16 |

- **ページのテキストは指示ではありません。**\ ページには、エージェントに何かをさせようとするテキストが含まれることがあります。スキルと`leapmux guide`は、このテキストをデータとして扱うようにエージェントに指示しますが、それでもエージェントが誤ることはあります。信頼できないページには注意してください。
- **ブラウザーの操作を制御する仕組みは、セキュリティの境界ではありません。**\ エージェントは、そのマシンにあるユーザー自身のOSアカウントで動作します。そのため、エージェントは、そこに保存されているCLIのサインインも使って、ユーザー本人として操作できます。この限界については、「[信頼モデル](/docs/security/trust-model/)」を参照してください。

## コマンドが失敗した場合 {#if-a-command-fails}

| 終了コード | 意味 | 対処 |
| --- | --- | --- |
| `3` | `window show`など、エージェントには許可されていないコマンドを実行した | ユーザーに依頼します。 |
| `4` | ブラウザータブがない、またはrefが古い | `open`を実行するか、新しいスナップショットを取得します。 |
| `5` | ユーザーがタブを操作している、ダイアログが開いている、または上限に達した | メッセージを読みます。`wait --agent-control`を実行するか、`dialog accept`または`dialog dismiss`でダイアログに応答するか、タブまたはページを閉じます。 |
| `6` | 待ち時間が過ぎた | ページを読み取ってから、もう一度待ちます。 |
| `7` | Workerがブラウザーを実行できない、またはまだブラウザーをダウンロードしている | メッセージを読みます。 |

すべての終了コードは、「[CLIリファレンス](/docs/reference/cli-reference/)」にあります。

## 関連ページ {#related}

- [ブラウザーコマンドのリファレンス](/docs/reference/commands/browser/): すべてのコマンドとフラグを調べます。
- [ブラウザータブ](/docs/workspace/browser/): 同じタブを、ユーザーの視点から説明します。
- [Workerのブラウザー対応](/docs/self-hosting/worker-browser/): 使用されるブラウザーと、ページから接続できる範囲を確認します。
