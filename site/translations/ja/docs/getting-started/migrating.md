---
title: "tmuxなどのツールから移行する"
description: "エージェント、シェル、スクリプトを、6つの手順でtmuxからLeapMuxに移行します。日常のtmux操作の対応表と、Orca、Herdr、Paseoのworktreeを引き継ぐ方法も掲載しています。"
type: docs
weight: 6
source_blob: e90725e157139f08c690d32c8be3e75a77738696
---

このページでは、`tmux`で行っている作業を、1セッションずつLeapMuxに移行します。移行の間、`tmux`は開いたままでかまいません。Orca、Herdr、cmux、T3 Code、Paseoを使っている場合は、「[別のツールから移行する](#move-from-another-tool)」に進んでください。

## 始める前に {#before-you-start}

- LeapMuxをインストールして開きます。手順とウィンドウの各部分については、「[クイックスタート](/docs/getting-started/quick-start/)」を参照してください。
- どの`tmux`セッションがあるかを確認します。`tmux ls`で一覧を表示できます。

用語は次のように変わります。

| tmux | LeapMux |
| --- | --- |
| セッション | ワークスペース |
| ウィンドウ | タブ |
| ペイン | タイル。1つ以上のタブが入ります。 |
| サーバー | LeapMuxのアプリまたはサービス。エージェントとシェルを動かし続けます。 |

最も大きく変わるのは、エージェントの表示方法です。`tmux`では、エージェントのターミナルが表示されます。LeapMuxでは、編集ごとの差分を含むチャットが表示されます。このチャットは、{{< agent-provider-count >}}種類の[対応エージェント](/agents/)で使えます。そのほかのエージェントは、これまでどおりターミナルタブで動作します。

## 作業を移行する {#move-your-work}

{{% steps %}}

### ランチャーを開く {#open-the-launcher}

`⌥⌘N` / `Ctrl+Alt+N`を押すか、左サイドバーの**Workspaces**の横にある**New Workspace**（**+**）をクリックします。ランチャー（タブを開くためのフォーム）が開きます。そこで最初のタブを開くと、LeapMuxがそのタブ用のワークスペースを作成します。

### tmuxでエージェントを終了する {#end-the-agent-in-tmux}

エージェントのターンが終わるのを待ってから、`tmux`でエージェントを終了します。エージェントは、会話をディスクに保存しています。1つの会話を2つのプログラムで同時に使わないでください。会話が破損することがあります。

### LeapMuxで会話を続ける {#continue-the-conversation-in-leapmux}

1. ランチャーで、**Agent**を選択したままにします。メッセージ入力欄の下で、`tmux`で使っていたエージェントを選択します。
2. メッセージ入力欄の上にあるフォルダーボタンをクリックし、エージェントを実行していたフォルダーを選択して、**Use Folder**をクリックします。
3. **Options**をクリックします。
4. **Resume an existing session**で、続ける会話を選択します。
5. `What did we do last?`のようなメッセージを入力し、**Send**をクリックします。

エージェントは、以前の会話を踏まえて応答します。チャットに古いメッセージが表示されないことがありますが、エージェントはその内容を覚えています。

左サイドバーに、新しいワークスペースが表示されます。そのタイトルをダブルクリックし、`tmux`セッションの名前を入力します。

### シェルを開く {#open-your-shells}

タブバーで**New Terminal**をクリックし、フォルダーを選択して、**Open Terminal**をクリックします。新しいタブでシェルが開きます。サーバーやログビューアーは、このシェルで起動します。

### タイルを配置する {#arrange-the-tiles}

2つのタイルを左右に並べるには、タブバーの右側にある**Split Vertically**をクリックします。上下に並べるには、**Split Horizontally**をクリックします。新しいタイルは空です。タブを右クリックして**Move to Tile**を選び、空のタイルを選択します。タイルをクリックして、そこに新しいタブを開くこともできます。

### 古いセッションを閉じる {#close-the-old-session}

すべてがLeapMuxで動作するようになったら、`tmux`セッションを閉じます。次のコマンドは、そのセッションでまだ動作しているすべてのプログラムを停止します。

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

`tmux`サーバーは、デタッチした後もプログラムを動かし続けます。LeapMuxで同じことをする場合は、初めてウィンドウを閉じる前に、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」をお読みください。

## 日常のtmux操作 {#your-daily-tmux-tasks}

`prefix`は`tmux`のプレフィックスキーで、デフォルトは`Ctrl+B`です。各ショートカットは、先にmacOS用、次にWindowsとLinux用を示しています。コマンドはLeapMuxのターミナルタブで実行します。`leapmux tree`は、各ワークスペース、タイル、タブのIDを表示します。`leapmux terminal attach`だけは、LeapMuxの外で、普段使うターミナルプログラムから実行するコマンドです。LeapMuxのターミナルをそこに表示します。

| 作業 | tmux | LeapMuxアプリ | コマンド |
| --- | --- | --- | --- |
| セッションを開始する | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| 動作中のものを一覧表示する | `tmux ls` | 左サイドバー | `leapmux tree` |
| 動かしたまま離れる | `prefix d` | [動き続けるもの](/docs/machines/keep-agents-running/)を確認してから、ウィンドウを閉じます。 | `Ctrl+]`で`leapmux terminal attach`から抜けます。 |
| 戻る | `tmux attach -t api` | LeapMuxを開き、ワークスペースをクリックします。 | `leapmux terminal attach <terminal>` |
| シェルのウィンドウを開く | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| 次のウィンドウに移動する | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| 左右に分割する | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| 上下に分割する | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| ウィンドウの名前を変更する | `prefix ,` | タブをダブルクリックします。 | `leapmux tab rename <tab> <title>` |
| スクロールしてさかのぼる | `prefix [` | スクロールするか、`⌥PageUp` / `Alt+PageUp`を押します。 | `leapmux terminal read <terminal> --scrollback` |
| ペインを閉じる | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| 一時的にシェルを開く | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| 対応が必要なペインを見つける | ウィンドウのベルマーク | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

新しいタブを開くショートカットなど、一部のショートカットはWebブラウザー自体が使用します。すべてのショートカットと変更方法については、「[キーボードショートカット](/docs/preferences/keyboard-shortcuts/)」を参照してください。

WindowsとLinuxのターミナルタブでは、`Ctrl+]`を押すと次のタブに移動するため、`leapmux terminal attach`から抜けることはできません。このコマンドをターミナルタブで実行する場合は、`--detach ctrl-b`を追加してください。`Ctrl+B`で抜けられるようになります。

`tmux`の機能の一部は、LeapMuxにはありません。

- LeapMuxにはプレフィックスキーがなく、`.tmux.conf`も読み取りません。
- タイルにはズーム機能がありません。`⇧⌘O` / `Ctrl+Shift+O`を押すと、タブをタイルの上のフローティングウィンドウに表示できます。
- 複数のターミナルに同時に入力することはできません。

## スクリプトを置き換える {#replace-your-scripts}

`tmux`用のスクリプトは、ペインに入力し、一定時間待ってから、画面を読み取ります。`leapmux`コマンドは、結果が出るまで自動的に待ちます。次の例は、LeapMuxのターミナルタブで実行してください。ターミナルタブでは、コマンドをすぐに使えます。ほかのターミナルで使う方法については、「[コマンドラインを使う](/docs/cli/cli-guide/)」を参照してください。Linux用の`.AppImage`パッケージには`leapmux`コマンドが含まれていないため、[コマンドもインストール](/docs/getting-started/installation/#install-the-leapmux-command)してください。

次の`tmux`スクリプトは、ペインでテストを実行し、必ず60秒待ちます。

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

LeapMuxで同じ作業をするには、次のようにします。2つ目のコマンドは、ターミナルに`DONE`が表示されると終了し、10分が経過すると失敗します。

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

エージェントにはターミナルは必要ありません。`<agent>`を、エージェントのタブのタイトルまたはIDに置き換えてください。エージェントの作業が終わると、返信が表示されます。

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## 別のツールから移行する {#move-from-another-tool}

Orca、Herdr、cmux、T3 Code、Paseoのworktreeは、通常のGit worktreeです。LeapMuxでは、worktreeを移動せずにそのまま開けます。

{{< callout type="warning" >}}
移行が終わるまで、古いツールでタスクを削除またはアーカイブしないでください。削除またはアーカイブすると、OrcaとPaseoはそのworktreeを削除し、Orcaはブランチも削除します。
{{< /callout >}}

1. リポジトリで`git worktree list`を実行します。各worktreeのフォルダーが表示されます。
2. 古いツールでエージェントを終了します。
3. LeapMuxで、タブバーの**New Agent**をクリックし、worktreeのフォルダーを選択します。
4. **Options**をクリックし、**Resume an existing session**で会話を探します。エージェントが会話を通常の場所に保存していれば、ここに表示されます。表示されない場合は、新しい会話を始めます。

次の点は、ツールごとに異なります。

- **Orca:** Orcaのワークスペースは1つのworktreeです。LeapMuxのワークスペースには、複数のworktreeやリポジトリのタブを入れられます。LeapMuxは`orca.yaml`のセットアップスクリプトを実行しないため、依存関係のインストールはエージェントに依頼してください。
- **Herdr:** スペースまたはワークスペース（workspace）はLeapMuxのワークスペースになり、ペインはタイルになります。エージェントはチャットになります。ターミナルの画面をそのまま使うには、ターミナルタブでエージェントを起動してください。
- **cmux:** 先に、cmuxの設定で「Clean Up Agent Worktrees」をオフにしてください。この設定は、作業を終えたエージェントのworktreeを削除するもので、デフォルトでオンになっています。スクリプトでは、`cmux chat send`を`leapmux agent send --wait`に置き換えます。
- **T3 Code:** スレッドはエージェントタブになります。LeapMuxは`t3.json`のセットアップスクリプトを実行しません。
- **Paseo:** セッションはエージェントタブになります。LeapMuxは`paseo.json`のセットアップフックを実行せず、`.worktreeinclude`に記載されたファイルもコピーしません。

各ツールの詳しい説明と、そのツールのほうが適している場合については、「[比較](/compare/)」の各ページを参照してください。

## エージェントに移行を任せる {#let-your-agent-do-it}

現在使っているコーディングエージェントに、次のプロンプトを貼り付けてください。

{{< copy-prompt label="コーディングエージェントに移行の計画を依頼する" >}}
https://leapmux.dev/agent-guide.md を読んでください。次に、このマシンのGitリポジトリ、インストール済みのコーディングエージェントのCLI、tmuxやworktree用のスクリプトを確認してください。LeapMuxの構成を提案し、インストールを手伝い、それぞれのスクリプトをleapmuxコマンドで書くとどうなるかを教えてください。私が同意するまで、何も変更しないでください。
{{< /copy-prompt >}}

## 次のステップ {#next-steps}

- [エージェントを並列で実行する](/docs/guides/parallel-agents/): 1つのタスクを、複数のエージェントとworktreeに分けます。
- [SSHでマシンを追加する](/docs/machines/ssh-hosts/): `ssh`とリモートの`tmux`セッションの代わりに使います。
- [キーボードショートカット](/docs/preferences/keyboard-shortcuts/): 最初に使うショートカットを覚え、ほかのショートカットも変更できます。
