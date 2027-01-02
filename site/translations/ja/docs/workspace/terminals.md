---
title: "ターミナル"
description: "シェルをタブで開く方法、1つのキーでタブの上にQuakeターミナルを表示する方法、終了したシェルをもう一度起動する方法、LeapMuxで選択できるシェルを設定する方法を説明します。"
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

ターミナルタブは、エージェントと同じマシンでシェルを実行します。このページでは、ターミナルを開く方法、1つのキーでタブの上にシェルを表示する方法、シェルが終了したときの動作を説明します。

シェルはプロファイルを読み込むため、使い慣れたプロンプト、エイリアス、`PATH`をそのまま使えます。`vim`、`htop`、`tmux`など、画面全体を使うプログラムも動作します。

## ターミナルを開く {#open-a-terminal}

1. [タブバー](/docs/workspace/open-a-tab/)の**New Terminal**をクリックするか、`⌘T` / `Ctrl+T`を押します。ランチャーが開きます。
2. フォルダーを確認し、必要に応じて変更します。ランチャーには、最初に[現在のタブのフォルダー](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)が設定されています。
3. 最初のコマンドを入力するか、入力欄を空のままにします。
4. `Enter`を押すか、**Open Terminal**または**Run in Terminal**をクリックします。

ランチャーがターミナルに置き換わります。コマンドを入力した場合、シェルはプロファイルを読み込んだ後に、そのコマンドを実行します。コマンドが終了しても、シェルは開いたままです。

{{< screenshot src="new-terminal-dialog" alt="ターミナル用のランチャー。Worker、シェル、フォルダー、Scratch、Gitモード、Optionsの各ボタンと、コマンド「git status -sb」、Keep Draftのチェックボックス、Run in Terminalボタンがある画面" caption="最初のコマンドの入力欄の上で、シェルとフォルダーを確認してください。" >}}

入力欄の上のボタンには、次の用途があります。

| ボタン | 用途 |
| --- | --- |
| Worker | シェルを実行するマシン |
| シェル | `bash`など、別のシェル |
| フォルダー | シェルを起動するフォルダー |
| **Scratch** | シェル用の[新しい空のフォルダー](/docs/agents/start-an-agent/#work-without-a-project) |
| Gitモード | 別のブランチまたは[worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | タイトル、または[子タブ](/docs/workspace/open-a-tab/#open-a-child-tab)の親タブ |

複数行のコマンドを書くには、`Shift+Enter`を押してください。**Keep Draft**を選択すると、ターミナルはバックグラウンドで開き、フォームは開いたままになるため、続けて次のターミナルを開けます。

フォームを使わずにシェルを起動するには、タブバーの矢印メニューを開き、**Terminals**の下でシェルを選択してください。この場合も、シェルは現在のタブのフォルダーで起動します。

## Quakeターミナル {#quake-terminal}

Quakeターミナルは、タブの上に重なって表示されるパネルの中のシェルです。新しいタブを開かずに、`git status`などの短いコマンドを実行するときに使います。名前は、ゲーム「Quake」のコンソールに由来します。

1. タブを選択します。シェルは、このタブのフォルダーで起動します。
2. ``⌃` `` / ``Ctrl+` ``を押します。`Esc`の下にあるキーを使います。Macでは、CommandキーではなくControlキーを使います。パネルが開きます。
3. パネルを隠すには、同じキーをもう一度押します。

{{< screenshot src="quake-terminal" alt="3つのタイルの上部を覆い、git diff --statの出力を表示している、半透明のターミナルのパネル" caption="Quakeターミナルは、使っている間、タイルの一部を覆います。" >}}

フォルダーごとに専用のQuakeターミナルがあります。同じフォルダーで作業するすべてのタブには、すべてのデバイスで同じシェルが表示されます。キーでパネルを表示または非表示にすると、使っているデバイスでのみ切り替わります。`leapmux terminal quake open`、`close`、`toggle`の各コマンドは、開いているLeapMuxウィンドウのうち、そのフォルダーのタブがあるすべてのウィンドウに適用されます。

パネルが隠れている間も、シェルは動作し続けます。シェルが終了するのは、`exit`を入力したとき、またはそのフォルダーを使う最後のタブを閉じるかアーカイブしたときです。次にキーを押すと、新しいシェルが起動します。

パネルの位置、サイズ、速度は、**Preferences → Terminal**で設定できます。

## コピー、貼り付け、スクロール {#copy-paste-and-scroll}

- **コピー:** テキストを選択してください。LeapMuxがすぐにコピーします。
- **貼り付け:** `⌘V` / `Ctrl+Shift+V`を押してください。
- **スクロール:** マウスホイールを使うか、`⌥PageUp`と`⌥PageDown` / `Alt+PageUp`と`Alt+PageDown`を押してください。ターミナルには、直近の1,000行が残ります。
- **タブの名前を変更する:** 名前をダブルクリックしてください。プログラムがウィンドウのタイトルを設定した場合、そのタイトルはタブのツールチップにだけ表示されます。
- **フォントと色:** テキストのサイズと背景は**Preferences → Terminal**で、カラーテーマは**Preferences → Appearance**で設定してください。

マウスでテキストを選択すると、選択した部分の横に小さなツールバーが開きます。

- **Quote**と**Paste into Chat**は、テキストをコードブロックとして、エージェントへのメッセージの下書きに追加します。
- **Comment**は、テキストに対する[下書きコメント](/docs/guides/review-a-change/)を書くときに使います。ほかのコメントとまとめて送信してください。
- **Ask in Side Chat…**\ は、テキストについて[サイドチャット](/docs/agents/side-chats/)で質問するときに使います。

{{< screenshot src="terminal-selection" alt="失敗したテストの出力を表示しているターミナルタブ。1行が選択され、その横の小さなツールバーに5つのボタンがあり、最後のボタンがAsk in Side Chatである画面" >}}

ターミナルでは指でテキストを選択できないため、このツールバーを使うにはマウスが必要です。`vim`など、一部のプログラムは、マウス入力を直接処理できます。WindowsとLinuxでこのようなプログラムのテキストを選択するには、`Shift`を押しながら選択してください。macOSでは、プログラムがマウス入力を処理している間、テキストを選択できません。

{{< screenshot src="terminal-pane" alt="git statusとgo testの出力を色付きで表示しているターミナルタブ" caption="ファイルの差分の横に表示したターミナルタブです。" >}}

ターミナルタブの点は、別のタブを見ている間に次のいずれかが起きたことを示します。

- プログラムが、ベルを鳴らしたか、通知を送りました。
- シェルが終了しました。
- シェルが起動しませんでした。

## シェルが終了したとき {#when-the-shell-ends}

ブラウザーを閉じたとき、別のワークスペースに切り替えたとき、接続が切れたときも、シェルは動作し続けます。戻ると、LeapMuxが現在の画面を表示します。Workerの再起動など、シェルが終了するケースについては、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

シェルが終了しても、タブは開いたままで、最後の出力と終了コードが表示されます。タブの名前には取り消し線が付きます。

- 同じフォルダーで新しいシェルを起動するには、`Enter`を押してください。以前の出力はその上に残ります。LeapMuxが最初のコマンドをもう一度実行することはありません。
- タブを閉じるには、`Ctrl+D`を押してください。

ターミナルタブを閉じると、LeapMuxはシェルと、シェルが起動したすべてのプログラムを停止します。プログラムがまだ動作している場合、LeapMuxは[先に確認します](/docs/workspace/tabs/#close-a-tab)。

## ターミナルでleapmuxコマンドを使う {#use-the-leapmux-command-in-a-terminal}

`leapmux`コマンドを使うと、シェルからワークスペースを操作できます。どのターミナルでも、そのターミナル専用にサインインされた状態でこのコマンドを使えます。ただし、LeapMux Desktopの`.AppImage`版は例外で、先に[コマンドをインストール](/docs/getting-started/installation/#install-the-leapmux-command)する必要があります。たとえば、次のコマンドは、タブの状態を表示します。

```sh
leapmux tab get
```

Quakeターミナルは、タブではなくフォルダーに属します。そのため、Quakeターミナルで`leapmux tab get`のようなコマンドを使うには、対象を指定する必要があります。「[タブの中で使うコマンド](/docs/cli/inside-a-tab/)」を参照してください。

スクリプトからターミナルを開き、その中でコマンドを実行し、出力を読み取る方法については、「[エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/)」と[ターミナルのコマンド](/docs/reference/commands/terminals/)を参照してください。

## LeapMuxで選択できるシェルを設定する {#choose-the-shells-that-leapmux-offers}

[Worker](/docs/machines/workers/)は、ターミナルを実行するプログラムで、起動時にシェルを探します。最初の選択肢はデフォルトのシェルです。その後に、`sh`、`bash`、`zsh`、`fish`、`nu`、`elvish`、`pwsh`、`powershell`のうち、Workerの`PATH`で見つかったものが並びます。

デフォルトのシェルは、次のうち、最初に見つかったものです。

1. `LEAPMUX_DEFAULT_SHELL`の値
2. `SHELL`の値
3. アカウントのログインシェル（WindowsではPowerShell）

別の一覧にするには、Workerの環境変数`LEAPMUX_SHELLS`を設定してください。シェルは`:`で区切ります。Windowsでは`;`で区切ります。それぞれ、名前または絶対パスで指定します。たとえば、`LEAPMUX_SHELLS=/bin/bash:fish`と設定すると、Workerはデフォルトのシェル、`/bin/bash`、`fish`を選択肢として表示します。

Workerがこれらの変数を読み込むのは、起動時だけです。サービスとして動作するWorkerには、シェルの変数が引き継がれません。Workerに変数を渡す方法については、「[サービスとして実行する](/docs/self-hosting/services/)」を参照してください。

## 問題が起きた場合 {#if-something-goes-wrong}

### シェルが一覧に表示されない {#a-shell-is-missing-from-the-list}

Workerがシェルを探すのは起動時だけで、探す場所はWorker自体の`PATH`だけです。次にWorkerが起動するまでは、ターミナルを開き、新しいシェルの名前を入力してください。今すぐWorkerにもう一度探させるには、[Workerを再起動](/docs/machines/workers/)してください。再起動すると、そのマシンのすべてのシェルと実行中のターンが終了するため、それらの作業が完了してから再起動してください。

### Quakeターミナルのキーが機能しない {#the-key-for-the-quake-terminal-does-nothing}

日本語キーボードでは、このキーでIMEの入力モードが切り替わることがあります。**Preferences → Keyboard Shortcuts**で、**Toggle Quake Terminal**に別のキーを設定してください。

### タブの名前が薄く表示される {#the-name-of-the-tab-is-faded}

マシンがオフラインになっているか、デバイスの接続が切れています。シェルはまだ動作している可能性があります。接続が回復すると、LeapMuxは出力をもう一度表示します。

## 関連ページ {#related}

- [エージェントを起動する](/docs/agents/start-an-agent/): フォルダーの選択方法と、ランチャーのほかの項目を確認します。
- [キーボードショートカット](/docs/preferences/keyboard-shortcuts/): ターミナルで使えるすべてのキーを確認します。
- [環境設定](/docs/preferences/settings/): フォント、色、Quakeターミナルを設定します。
