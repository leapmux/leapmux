---
title: "コマンドラインを使う"
description: "leapmuxコマンドを使えるようにし、サインインして、エージェント、ターミナル、ファイルをシェルから操作します。対象の指定、出力の読み取り、コマンドが拒否する操作も説明します。"
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

`leapmux`コマンドを使うと、アプリで行う操作をシェルで実行できます。エージェントを起動したり、メッセージを送ったり、ターミナルを開いたり、それぞれの状況を表示したりできます。`lmx`は、このコマンドの短縮名です。

## コマンドを使えるようにする {#get-the-command}

| 使う場所 | 必要な操作 |
| --- | --- |
| LeapMuxのタブ | ありません。コマンドはすでに使える状態で、サインインも済んでいます。 |
| macOSでLeapMux Desktopを使っている場合の、自分のターミナル | **Preferences → Developer Tools**を開き、**Terminal**をオンにします。「[開発者ツールをセットアップする](/docs/cli/developer-tools/)」を参照してください。 |
| WindowsのLeapMux Desktop、または`.deb`パッケージのLeapMux Desktopを使っている場合の、自分のターミナル | ありません。インストーラーがコマンドを追加しています。 |
| そのほかのコンピューター | [`leapmux`コマンドをインストールします](/docs/getting-started/installation/)。 |

シェルがコマンドを見つけられることを確認するには、`leapmux --version`を実行してください。

LeapMux Desktopの`.AppImage`にはこのコマンドが含まれていないため、そのタブでもコマンドを使えません。対処方法については、「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。

## サインインする {#sign-in}

LeapMuxのタブで使う場合は、サインインは不要です。LeapMuxが同じコンピューターで動作している場合、つまりSoloモードのLeapMux Desktopまたは`leapmux up`を使っている場合も、サインインは不要です。

別のマシンにあるHubを使う場合は、一度サインインしてください。アドレスは、使用するHubのアドレスに置き換えてください。

```sh
leapmux auth login --hub https://hub.example.com
```

ブラウザーが開き、コマンドを承認するかどうかを尋ねます。ブラウザーがないマシンでは、`--device-code`を追加してください。コマンドは、別のデバイスで開けるアドレスとコードを出力します。

- **有効期間:** サインインは、使用すると自動的に更新されます。{{< duration refresh-token >}}使わないと無効になり、使い続けた場合でも遅くとも{{< duration absolute-cap >}}で無効になります。
- **許可される操作:** Hubの管理と開発者ツールのセットアップを除き、自分ができる操作をすべて実行できます。許可する範囲を狭めるには、`--scope "file:read git:read"`のように権限を列挙してください。すべての権限については、「[アプリの認可](/docs/self-hosting/app-authorization/)」を参照してください。
- **1つのHubに1つのサインイン:** 同じHubに新しくサインインすると、以前のサインインは無効になります。両方を維持するには、2つ目のサインインを使うすべてのコマンドで、変数`LEAPMUX_CONTROL_CONFIG_DIR`に新しいフォルダーを設定してください。
- **複数のHub:** `leapmux auth list`はサインインの一覧を表示し、`leapmux auth use <url>`はデフォルトのHubを選択し、`leapmux auth logout`はサインインを終了します。

無人で実行するジョブには、トークンを使ってください。方法については、「[CIからエージェントを実行する](/docs/guides/run-in-ci/)」を参照してください。

## 最初のコマンドを実行する {#run-your-first-commands}

次のコマンドは、エージェントを起動し、タスクを渡し、最後に閉じます。LeapMuxのタブ、またはLeapMuxが動作しているコンピューターの自分のターミナルで実行してください。プロジェクトのフォルダーで始めてください。

1. ワークスペースと、その中のタブを表示します。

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

   タブの前にある8文字は、そのIDの先頭部分です。

2. タイトルを指定して、エージェントを起動します。

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   エージェントは、アプリのタブとして開きます。自分のターミナルで実行する場合、[ワークスペースが複数ある](#where-a-new-tab-opens)ときは`--workspace <title>`を追加します。

3. メッセージを送り、返信を待ちます。

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   コマンドは、エージェントの最後の返信を出力します。エージェントが先に承認を必要とする場合、コマンドは終了コード6で終了します。その場合は、アプリまたは[`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve)でエージェントに応答します。

4. エージェントを閉じます。`--worktree keep`を指定すると、ファイルとブランチはそのまま残ります。

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help`は、各コマンドを例とともに説明します。「[コマンドリファレンス](/docs/reference/commands/)」にも同じ内容があります。

## 対象を指定する {#choose-a-target}

`<agent>`、`<terminal>`、`<workspace>`、`<worker>`などの引数には、次のいずれかの形式を指定します。

| 形式 | 例 | 選択される対象 |
| --- | --- | --- |
| ID、またはIDの先頭部分 | `87a1` | このIDを持つ対象です。4文字以上を指定してください。 |
| タイトルまたは名前 | `tests` | このタイトルまたは名前を持つタブ、ワークスペース、Workerです。大文字と小文字は区別されません。 |
| `id:`、`title:`、`name:` | `name:build-box` | それぞれ、IDだけ、タブまたはワークスペースの正確なタイトルだけ、Workerの正確な名前だけに一致します。スクリプトではこの形式を使ってください。 |
| `ssh:<host>` | `ssh:gpu-box` | [SSHで接続する](/docs/cli/remote-commands/#use-a-machine-over-ssh)マシン |
| `self` | `self` | タブの中では、そのタブ自体、またはそのタブが属するタイル、ワークスペース、Worker |
| `parent`、`children` | `children` | エージェントのタブの中では、そのエージェントを起動したエージェント、またはそのエージェントが起動したエージェント |

タイトルが複数のタブに一致する場合、コマンドは何も変更せず、一致したタブの一覧を表示します。IDを使うか、`--workspace <workspace>`を追加してください。

### 新しいタブが開く場所 {#where-a-new-tab-opens}

タブの中では、新しいエージェントやターミナルは、そのタブの横に、同じマシンの同じフォルダーで開きます。自分のターミナルでは、開く場所をコマンドに指定してください。

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- オンラインのWorkerが1つだけの場合は、`--worker`を省略できます。ワークスペースが1つだけの場合は、`--workspace`を省略できます。
- このコンピューターのLeapMuxを使い、`--worker`を指定しない場合は、`--dir`を省略できます。この場合、タブはシェルの現在のフォルダーで開きます。
- `~`で始まるパスは、引用符で囲んでください。引用符がないと、シェルが`~`を手元のコンピューターのホームフォルダーに置き換えるため、別のマシンでは正しいパスになりません。
- 自分でコマンドを入力すると、アプリは新しいタブに切り替わります。スクリプトまたはエージェントが実行したコマンドは、タブをバックグラウンドで開きます。この動作は、`--focus`と`--no-focus`で変更できます。

毎回同じフラグを指定しなくても済むように、`leapmux context use --worker build-box --workspace Shop`で値を保存できます。`leapmux context show`は保存した値を出力し、`leapmux context clear`は保存した値を削除します。タブの中のコマンドは、保存した値ではなく、そのタブのワークスペースとマシンを使います。

## 出力を読み取る {#read-the-output}

| フラグ | 出力 |
| --- | --- |
| なし | 人が読むための表とテキスト |
| `-q` | IDだけ（1行に1つ） |
| `--json` | 1行の`{"data": …}`。失敗した場合は`{"error": …}` |
| `--format ndjson` | 外側の`data`がないJSON（1行に1つのオブジェクト） |
| `--format tsv` | タブ文字で区切った列 |

`--json`を指定すると、結果もエラーも標準出力に出力されます。次の例は、現在作業中のすべてのエージェントのタイトルを出力します。

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

スクリプトでは、終了コードも使えます。各コードの意味と対処方法は、「[CLIリファレンス](/docs/reference/cli-reference/#exit-codes)」にあります。

## コマンドが拒否する操作 {#what-a-command-refuses}

誤ったコマンドから作業を守るために、5つの確認が行われます。追加すべきフラグ、または先に実行すべきコマンドは、エラーメッセージに表示されます。

| コマンドが行おうとする操作 | 終了コード | それでも実行する場合 |
| --- | --- | --- |
| コマンドの実行元であるタブ、タイル、ウィンドウ、ワークスペースを閉じる | 5 | `--allow-self` |
| 作業中のタブを閉じる、または再起動する | 5 | `--allow-busy` |
| ピン留めしたタブを、単独で、または親タブ、タイル、ウィンドウと一緒に閉じる | 1 | 先に`leapmux tab unpin <tab>`を実行する |
| Worktreeの最後のタブ、またはほかのどこにもない変更を含むブランチの最後のタブを閉じる | 2 | `--worktree keep`、`push`、`discard`のいずれか |
| ほかのどこにもないコミットを削除する、または未コミットの変更があるworktreeを削除する | 5（`--worktree discard`の場合は2） | `--force` |

- `keep`は、ファイルとブランチをそのまま残します。`push`は、先にブランチの最後のコミットをプッシュします。変更内容はコミットされず、ファイルに残ります。`discard`は、worktreeとそのブランチを削除します。選び方については、「[Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/)」を参照してください。
- `git branch delete`、`worktree remove`、`--worktree discard`は、削除したブランチが指していたコミットIDと、ブランチを復元するコマンドを出力します。
- タブを閉じると、ほかのマシンにあるものも含めて、その子タブも閉じます。子タブも閉じるコマンドでは、`--worktree keep`だけを使えます。

タブの中では、読み取りだけを行うコマンドは、対象を指定しない場合にそのタブ自体を使います。エージェント、ターミナル、タブ、タイル、ワークスペースを変更するコマンドでは、必ず対象を指定する必要があります。

## 問題が起きた場合 {#if-something-goes-wrong}

`leapmux doctor`を実行してください。このコマンドは、ローカルのサービス、Hub、サインイン、Workerを確認します。

- **「no Hub selected」と表示される:** コマンドは、どのHubを使うかを判断できません。`--hub <url>`を指定するか、サインインしてください。コマンドがHubを探す場所の一覧は、「[Hubの決定順序](/docs/reference/cli-reference/#hub-resolution-order)」にあります。タブの中では、[一部のコマンド](/docs/cli/inside-a-tab/#what-a-tab-cannot-do)に自分のサインインが必要です。
- **コマンドの出力に、自分のコンピューターのLeapMuxが表示されない:** Hubにサインインすると、コマンドはそのHubを使います。自分のコンピューターのLeapMuxを使うには、そのLeapMuxのタブでコマンドを実行するか、`leapmux auth logout`でHubからサインアウトしてください。
- **コマンドがWorkerの鍵を拒否する:** 受け入れる前に、[鍵を確認](/docs/machines/workers/#when-the-key-of-a-machine-changed)してください。
- **`-`で始まるメッセージが、不明なフラグと見なされて失敗する:** `leapmux agent send tests -- "-v is the verbose flag"`のように、メッセージの前に`--`を付けてください。

## 関連ページ {#related}

- [開発者ツールをセットアップする](/docs/cli/developer-tools/): コマンド、補完機能、スキルを各マシンにインストールします。
- [エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/): スクリプトを作るための次のステップです。
- [別のマシンのサービスに接続する](/docs/machines/tunnels/): `leapmux tunnel`で、別のマシンのポートを開きます。
- [CLIリファレンス](/docs/reference/cli-reference/): 短縮名、終了コード、変数、ファイルを調べます。
