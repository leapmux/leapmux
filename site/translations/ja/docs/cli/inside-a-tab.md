---
title: "タブの中で使うコマンド"
description: "LeapMuxのタブがエージェントやスクリプトに提供するもの（leapmuxコマンド、サインイン情報、一時ファイル用のフォルダー）と、タブではできないことを説明します。"
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

LeapMuxのタブの中で動作するエージェントやスクリプトは、セットアップなしで`leapmux`コマンドを使えます。このページでは、タブがコマンドに提供するもの、タブが拒否する操作、スクリプトから作業の状況をユーザーに知らせる方法を説明します。

## タブがコマンドに提供するもの {#what-a-tab-gives-to-a-command}

- **コマンド:** `leapmux`と`lmx`は`PATH`にあり、マシンに合ったバージョンです。LeapMux Desktopの`.AppImage`にだけは、これらのコマンドが含まれていません。
- **サインイン:** Workerは、そのすべてのタブ用に、ユーザーのアカウントの認証情報を1つ保持します。この認証情報では、コマンドを実行したタブだけでなく、ユーザーのすべてのワークスペースとマシンにアクセスできます。Workerで最後のエージェントまたはターミナルが閉じると、失効します。
- **デフォルトの対象:** `self`は、そのタブ自体を指します。新しいエージェントやターミナルは、そのタブの横に、同じマシンの同じフォルダーで開きます。
- **一時ファイル用のフォルダー:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir)に、そのパスが入っています。

コマンドがどのタブとして動作するかを確認するには、次のコマンドを実行してください。

```sh
leapmux whoami
```

LeapMuxは、この情報を`LEAPMUX_CONTROL_TAB_ID`などの環境変数で渡します。変数の一覧は、「[CLIリファレンス](/docs/reference/cli-reference/#variables-in-a-tab)」にあります。これらの変数を自分で設定しないでください。

[Quakeターミナル](/docs/workspace/terminals/#quake-terminal)は、タブではなくフォルダーに属します。そこでは、`self`はターミナルまたはマシンを指します。タブまたはエージェントに対するコマンドでは、対象を指定する必要があります。

## タブではできないこと {#what-a-tab-cannot-do}

タブの認証情報でできることは、自分でサインインした場合よりも限られます。

- **管理:** `leapmux admin`は、タブの中では動作しません。
- **ワークスペース:** タブは、通常のワークスペースの作成、名前の変更、アーカイブ、削除を実行できません。[オートメーション](/docs/automations/)の作成、編集、削除を行うと、Workerを通じてそのオートメーション専用のワークスペースが作成、名前変更、または削除されます。
- **自分のアカウント:** `leapmux settings`、`leapmux auth`、`leapmux worker rename`、`leapmux worker deregister`、`leapmux worker key`、`leapmux worker email-instructions`は、タブの認証情報を使いません。これらのコマンドは、LeapMuxがSoloモードで動作しているマシンで使えます。ほかのマシンでは、そのマシンで`leapmux auth login`を実行する必要があります。実行した後は、そのマシンのエージェントもこのサインインを使えます。
- **別のHub:** `leapmux browser`と、アーティファクトを公開する各コマンドは、そのタブのために動作するため、`--hub`を指定できません。該当するコマンドは、`leapmux artifact publish`、`leapmux artifact revise`、`leapmux artifact group publish`、ファイルまたはマニフェストを指定した`leapmux artifact group revise`、`leapmux artifact group create`です。`--hub`を指定したほかのコマンドは、ユーザー自身のサインインを使います。
- **SSHのマシン:** `leapmux ssh list`と`leapmux ssh get`だけを使えます。`--ssh`を指定したコマンドは、すでに接続されているマシンを使えます。
- **自分の権限:** エージェントは、自分が出した質問や承認リクエストに、自分で応答できません。自分のモデルと推論強度は変更できますが、権限は変更できません。`/clear`と`/compact`を除き、自分自身にスラッシュコマンドを送ることもできません。エージェントが開いたり変更したりしたターミナル、別のエージェント、またはオートメーションが、これらの操作を代わりに行うこともできません。ただし、エージェントは、自分を開いたエージェントを除くほかのエージェントに対しては、これらの操作をすべて行えます。
- **共有メモリのルール:** エージェントは、[共有メモリ](/docs/workspace/shared-memory/)を読み取り、エントリー、ロール、指示、共有メモリの設定、起動時のデフォルトを変更できます。影響の大きいエントリーの変更と、ロール、指示、共有メモリの設定、起動時のデフォルトに対するすべての変更はすぐに適用され、共有メモリがオフの間でも「[対応が必要なタブ](/docs/workspace/attention/)」にレビューカードが表示されます。エージェントは、レビューカードを閉じたりスヌーズしたりすること、リモートの変更やファイル一致に関する質問への応答、リポジトリの関連付け、メモのインポートはできません。
- **自分自身:** タブが自分自身を閉じたり再起動したりできるのは、`--allow-self`を指定した場合だけです。

この認証情報でアクセスできる範囲については、「[信頼モデル](/docs/security/trust-model/)」を参照してください。

## LEAPMUX_DIRに一時ファイルを保存する {#keep-scratch-files-in-leapmux_dir}

エージェントとターミナルでは、変数`LEAPMUX_DIR`に、リポジトリの最上位にある`.leapmux`フォルダーのパスが入っています。リポジトリの外では、このフォルダーは作業フォルダーの中にあります。worktreeごとに専用のフォルダーがあります。

その中の`tmp`フォルダーにファイルを書き込み、そのパスをコマンドに渡します。

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **`${LEAPMUX_DIR:?}`のように、`:?`を付ける:** 変数が空の場合、コマンドが停止します。この確認がないと、`"$LEAPMUX_DIR/tmp"`は`/tmp`になります。これは、マシンのすべてのプログラムが共有するフォルダーです。
- **別のエージェントには、変数ではなく絶対パスを渡す:** 別のworktreeにあるエージェントでは、`LEAPMUX_DIR`の値が異なります。`--file`の引数には変数を使っても問題ありません。ファイルを読み取るのは自分のシェルだからです。
- **LeapMuxの外で使う場合:** リポジトリのフォルダーで、変数を自分で設定します。

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux自身は、次のフォルダーを使います。

| フォルダー | 内容 | Gitが無視するか |
| --- | --- | --- |
| `plans` | エージェントの各計画のコピー | はい |
| `uploads` | LeapMuxがエージェントのために保存する添付ファイル | はい |
| `ledgers` | エージェントが長いタスクの間に残すメモ | はい |
| `tmp` | 一時ファイル | はい |
| `conf` | [リポジトリのロール](/docs/workspace/shared-memory/#share-roles-in-a-repository)用の`roles.yaml`など、Gitにコミットするチームの設定 | いいえ |

LeapMuxは、最初の4つを`.git/info/exclude`に追加します。これは、自分のリポジトリのコピーにだけ存在する、Gitが無視するファイルの一覧です。`.gitignore`は変更されません。

## 子タブを開く {#open-child-tabs}

子タブは、サイドバーで親タブの下に表示され、親タブを閉じると一緒に閉じます。補助のエージェントを起動するエージェントは、子タブを使います。これにより、どのタブが関連しているかをユーザーが見分けられます。

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- `--child`がない場合、新しいタブに親タブはありません。エージェントが開いたタブでも同じです。
- `--parent <tab>`は、別の親タブを選択します。このフラグは、LeapMuxの外のシェルでも使えます。親タブにできるのは、エージェントまたはターミナルのタブだけです。
- `--child`または`--parent`を付けて開いたタブは、初期状態で`--attention delegated`になり、親タブが監視している間は、そのタブのアラートがユーザーに通知されません。ユーザーに直接通知するには`--attention normal`を、そのタブからの通知をすべて抑制するには`--attention muted`を指定してください。
- `leapmux tab set-parent <tab> <parent>`は、開いているタブを別のタブの下に移動します。`leapmux tab set-parent <tab> --top-level`は、そのタブを親タブの下から出し、親タブに委任中のタブであれば`normal`に戻します。両方のタブは、同じワークスペースにある必要があります。
- `leapmux tab set-attention <tab> <normal|delegated|muted>`は、開いているタブの通知モードを変更します。

子タブでは、別のフォルダー、別のworktree、別のマシンも使えます。

## 状況をユーザーに知らせる {#tell-the-user-what-happens}

スクリプトごとに異なる`--key`を指定してください。タブには、最後に設定したステータスが表示されます。同じキーで再度設定すると、そのキーのステータス全体が置き換わります。そのキーのステータスを消去した後にほかのステータスが残っていれば、そのうち最後に設定したものが表示されます。

次の例では、スクリプトが進捗を報告し、テストの失敗を表示してから、自分のステータスを消去します。

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

トーンには、`neutral`、`success`、`warning`、`error`があります。`--progress`を省略すると、そのステータスから進捗率が消えます。ステータスは、置き換えるか消去するまで残ります。タブが閉じた場合や、そのタブのWorkerが停止した場合も、ステータスは消えます。

[自作のスキルでマイルストーンを表示する](/docs/cli/agent-skills/#show-milestones-in-your-own-skills)には、`leapmux guide tab-status`で組み込みのガイドをエージェントに渡してください。

開いているすべてのLeapMuxウィンドウに、通知を送れます。ウィンドウが隠れているときは、**Desktop notifications**をオンにしていれば、デスクトップ通知も届きます。

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

通知を送信したエージェントタブまたはターミナルタブをLeapMuxが特定できる場合は、通知のボタンをクリックするとそのタブが開きます。別のタブやワークスペースを開くには、`--tab <tab>`または`--workspace <workspace>`を使ってください。

開いているすべてのウィンドウでタブを前面に表示するには、`leapmux tab reveal <tab>`を使います。

ユーザーにレポートやファイルを渡すには、[アーティファクト](/docs/workspace/artifacts/)を公開します。

## 問題が起きた場合 {#if-something-goes-wrong}

- **シェルが`leapmux`を見つけられない:** マシンで`.AppImage`が動作しているか、シェルのプロファイルが`PATH`を置き換えています。後者の場合は、`"$LEAPMUX_CONTROL_CLI"`を実行してください。この変数には、コマンドの絶対パスが入っています。
- **別の`leapmux`が先に実行される:** 問題はありません。プロファイルが別のバージョンを`PATH`の先頭に置いている場合、そのプログラムは、タブに合ったバージョンにコマンドを引き渡します。この動作を止めるには、`LEAPMUX_NO_CONTROL_HANDOFF=1`を設定してください。
- **「no Hub selected」と表示される:** このコマンドには、[自分のサインイン](#what-a-tab-cannot-do)が必要です。
- **「not allowed for delegation tokens」と表示される:** タブの認証情報（委任トークン）では、このコマンドは許可されていません。LeapMuxの外のシェル、またはアプリで実行してください。

## 関連ページ {#related}

- [エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/): スクリプトやエージェントが、ほかのエージェントを待てるようにします。
- [エージェントにブラウザーを使わせる](/docs/cli/agent-browser/): タブからページを開いて確認します。
- [タブを開く](/docs/workspace/open-a-tab/#open-a-child-tab): アプリでの親タブと子タブについて説明します。
