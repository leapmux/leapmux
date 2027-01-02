---
title: "キーボードショートカット"
description: "macOS、Windows、LinuxでのLeapMuxのショートカット、Webブラウザー自体が使用するキー、メッセージの送信キー、ショートカットの変更方法を説明します。"
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

このページでは、LeapMuxのキーボードショートカットの一覧と、その変更方法を示します。LeapMuxのボタンやメニュー項目にも、現在のショートカットが表示されます。

## 最初に覚えるショートカット {#learn-these-first}

| 操作 | macOS | Windows / Linux |
| --- | --- | --- |
| 新しいエージェントを開く | `⌘N` | `Ctrl+N` |
| 新しいターミナルを開く | `⌘T` | `Ctrl+T` |
| すぐに使えるシェルを、どのタブの上でも開閉する | ``⌃` `` | ``Ctrl+` `` |
| 対応が必要な次のタブに移動する | `⌘J` | `Ctrl+J` |
| タブ、ファイル、コマンドを検索する | `⌘K` | `Ctrl+K` |
| メッセージを送る（エージェントの作業中も同じ） | `⌘Enter` | `Ctrl+Enter` |
| タイルを2列に分割する | `⇧⌘\` | `Ctrl+Shift+\` |

macOSでは、`⌘`はCommand、`⇧`はShift、`⌥`はOption、`⌃`はControlです。

## Webブラウザー自体が使用するキー {#keys-that-a-web-browser-keeps-for-itself}

LeapMuxをWebブラウザーで使用する場合、一部のキーはブラウザーが処理し、LeapMuxには渡されません。どのキーが該当するかは、ブラウザーによって異なります。ChromeとEdgeは、次のキーをすべて処理します。

| キー | ブラウザーの動作 | LeapMuxで代わりに使用するもの |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | ブラウザーのウィンドウを開く | タブバーの**New Agent**ボタン |
| `⌘T` / `Ctrl+T` | ブラウザーのタブを開く | タブバーの**New Terminal**ボタン |
| `⌘W` / `Ctrl+W` | LeapMuxを表示しているブラウザーのタブを閉じる | LeapMuxのタブの\ **×** |
| `⇧⌘T` / `Ctrl+Shift+T` | ブラウザーのタブをもう一度開く | タブの右クリックメニューの**Reopen Closed Tab** |
| `⇧⌘N` / `Ctrl+Shift+N` | プライベートウィンドウを開く | タブの右クリックメニューの**Reopen Closed Tab** |
| `Ctrl+PageUp`、`Ctrl+PageDown`（WindowsとLinux） | ブラウザーのタブを切り替える | `Ctrl+Shift+[`、`Ctrl+Shift+]` |

すべてのショートカットを使用するには、次のいずれかの方法を選択してください。

- LeapMux Desktopを使用します。
- ChromeまたはEdgeで、ブラウザーのメニューからLeapMuxをアプリとしてインストールします。インストールしたアプリのウィンドウでは、ブラウザーがこれらのキーをLeapMuxに渡します。
- [コマンドに別のキーを割り当てます](#change-a-shortcut)。

## コマンドパレットで検索する {#find-anything-with-the-command-palette}

コマンドパレットは、LeapMuxで開けるものをすべて、1か所で探せる検索フィールドです。`⌘K` / `Ctrl+K`を押すか、`Shift`をすばやく2回押してください。ターミナルやブラウザータブにフォーカスがあるときも、コマンドパレットのショートカットが優先されます。ターミナルでは、Shiftキーを2回押してもコマンドパレットを開けます。

文字をいくつか入力し、`↑`と`↓`で項目を選択して、`Enter`を押してください。コマンドパレットは、次のものを検索します。

- 応答を待っている、すべてのワークスペースの承認リクエストと質問。項目を選択すると、タブが開いてリクエストが表示されます。コマンドパレットがリクエストに応答することはありません。
- 最近のナビゲーション履歴。応答を待っているリクエストと質問のすぐ下に表示されます。
- ワークスペースと、開いているタブ。10番目以降のタブも含みます。
- アクティブなブランチで変更されたファイル
- [共有メモリ](/docs/workspace/shared-memory/)のエントリー。1語以上入力すると、検索の対象になります。
- 対象エージェントのスキルとコマンド
- 対象のエージェントまたは下書きの[設定](/docs/agents/chat/#change-the-settings-during-a-session)。1文字以上入力すると、検索の対象になります。`opus`や`xhigh`では、選択肢そのものが見つかります。`model`では、モデルの一覧を開く**Switch Model…**\ が見つかります。この一覧から検索に戻るには、`Esc`を押してください。
- LeapMuxのコマンド。項目には、そのコマンドのショートカットも表示されます。

検索の先頭に接頭辞を付けると、一覧を絞り込めます。

- `/`は、対象エージェントのスキル、コマンド、設定だけを検索します。別の対象エージェントや下書きを選ぶには、**Change…**\ をクリックしてください。`Enter`を押すとスキルがコンポーザーに準備され、`⌘Enter` / `Ctrl+Enter`を押す（または**Run**をクリックする）とすぐに実行されるかキューに追加されます。アクティブなエージェントがアイドル状態でコンポーザーが空の場合、`/compact`や`/clear`などの組み込みコマンドは`Enter`ですぐに実行されます。
- `>`は、LeapMuxのコマンドと対象エージェントの設定だけを検索します。
- `@`は、ワークスペース、タブ、共有メモリ、ブランチで変更されたファイルだけを検索します。

`Shift`を2回押す操作を別のツールで使っている場合は、**Preferences → Keyboard Shortcuts**を開き、**Open the command palette with Shift Shift**をオフにしてください。この変更は、現在使用しているデバイスにだけ適用されます。

## メッセージを送る {#send-a-message}

コンポーザーは、チャットの下にあるメッセージ入力欄です。デフォルトの設定では、次のキーを使用します。

| キー | 機能 |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | メッセージを送信します。エージェントの作業中は、メッセージが実行中のターンに送られます。 |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | メッセージをキューに送ります。エージェントは、実行中のターンの後にメッセージを読みます。 |
| `Enter` | 改行します。 |

コンポーザーの\ **+**\ メニューにある2つのスイッチで、これらのキーを変更できます。1つ目は、macOSでは**Send with ⌘⏎**、WindowsとLinuxでは**Send with Ctrl+⏎**\ です。2つ目は**Send and Steer**で、メインのキーで実行中のターンに送るかどうかを決めます。

| Send with ⌘⏎ | Send and Steer | 実行中のターンに送る | キューに送る | 改行 |
| --- | --- | --- | --- | --- |
| オン | オン | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| オン | オフ | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| オフ | オン | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| オフ | オフ | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

**Send**ボタンは、メインのキーと同じ動作をします。

エージェントが、ターンの実行中にメッセージを読めないことがあります。その場合、**Send and Steer**がオンであれば、メッセージはキューで待機します。オフであれば、`⌥` / `Alt`を加えたキーは[**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)と同じ動作をし、エージェントは次にそのメッセージを読みます。

### 待機中のメッセージをすぐに送る {#send-a-waiting-message-now}

コンポーザーが空のとき、`⌘Enter` / `Ctrl+Enter`はキューを操作します。一時停止しているキューを再開します。また、エージェントが現在受け取れる最初のメッセージを、実行中のターンに送ります。そのメッセージに**Steer**ではなく[**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)と表示されている場合、このキーはそのボタンと同じ動作をします。

キューが、エージェントへの再サインインを待っている場合は、同じキーで**Recover Login**ダイアログが開きます。このキーを押しても、ダイアログの内容が確定されることはありません。

## すべてのデフォルトのショートカット {#all-default-shortcuts}

以下の操作のうち、**Preferences → Keyboard Shortcuts**の一覧にあるものは、そこに表示される英語の名前で示します。「Unbound」は、その操作にまだキーが割り当てられていないことを意味します。

{{< table-filter placeholder="操作、キー、またはセクションでショートカットを絞り込む…" class="lm-table-filter--shortcuts" >}}

### アプリとワークスペース {#app-and-workspaces}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | WindowsとLinuxでは、ターミナルにフォーカスがあると、このキーはターミナルに渡されます。 |
| Command Palette | `⌘K` | `Ctrl+K` | [タブ、ファイル、コマンドを検索します](#find-anything-with-the-command-palette)。`Shift`を2回押しても、同じように開きます。 |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | [グローバル検索](/docs/workspace/search/)を開きます。WindowsとLinuxでは、ターミナルにフォーカスがあると、`Ctrl+Shift+F`は代わりにターミナル内検索に使われます。大きい表示に切り替えられるランチャーでは、このキーで大きい表示を切り替えます。 |
| Find in Active Pane | `⌘F` | `Ctrl+F` | アクティブなチャット、ファイル、アーティファクト、またはターミナルで[Findバー](/docs/workspace/search/#find-inside-one-tab)を開きます。WindowsとLinuxでは、ターミナルにフォーカスがあると、`Ctrl+F`はターミナルに渡されます。 |
| Next Search Result | `F4` | `F4` | グローバル検索の次の結果に移動します。 |
| Previous Search Result | `⇧F4` | `Shift+F4` | グローバル検索の前の結果に移動します。 |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | ランチャーを開きます。最初のタブを開くと、ワークスペースが作成されます。 |
| New Scratch Agent | Unbound | Unbound | [スクラッチフォルダー](/docs/agents/start-an-agent/#work-without-a-project)が選択された状態でランチャーを開きます。 |
| New Scratch Terminal | Unbound | Unbound | ターミナル用のランチャーを、同じように開きます。 |
| New Automation… | Unbound | Unbound | 新しい[オートメーション](/docs/automations/)を作成するフォームを開きます。 |
| Open Side Chats | Unbound | Unbound | 自分の[サイドチャット](/docs/agents/side-chats/#find-a-side-chat-again)の一覧を開きます。 |
| Open Memory | Unbound | Unbound | [共有メモリ](/docs/workspace/shared-memory/)を開きます。 |
| メニュー、検索、またはダイアログを閉じる | `Esc` | `Esc` | 一度に1つずつ閉じます。このキーは変更できません。 |

### タブ {#tabs}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | [現在のタブのフォルダー](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)が選択された状態でランチャーを開きます。 |
| New Terminal | `⌘T` | `Ctrl+T` | ターミナル用のランチャーを、同じように開きます。 |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | 新しいブラウザータブのフォームを開きます。 |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | 新しい[コンピュータータブ](/docs/workspace/computer/)のフォームを開きます。 |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T`または`⇧⌘N` | `Ctrl+Shift+T`または`Ctrl+Shift+N` | |
| Switch to Tab 1～9 | `⌘1`～`⌘9` | `Ctrl+1`～`Ctrl+9`、または`Alt+1`～`Alt+9` | フォーカスのあるタイルに表示されている順に、下書きも含めてタブを数えます。テンキーの数字は、ここでは機能しません。 |
| Previous Tab | `⇧⌘[`または`⌘PageUp` | `Ctrl+Shift+[`または`Ctrl+PageUp` | LeapMux Desktopでは、`Ctrl+Shift+Tab`でも前のタブに移動できます。 |
| Next Tab | `⇧⌘]`または`⌘PageDown` | `Ctrl+Shift+]`または`Ctrl+PageDown` | LeapMux Desktopでは、`Ctrl+Tab`でも次のタブに移動できます。 |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | 対応が必要な次のタブを、すべてのワークスペースから探します。質問と承認リクエストが優先されます。WindowsまたはLinuxでターミナルにフォーカスがあるときは、`Ctrl+Shift+J`を押してください。 |
| Toggle Floating Tab | Unbound | Unbound | タブをフローティングウィンドウに移動するか、メインウィンドウに戻します。 |
| Locate Active Tab | Unbound | Unbound | 現在のタブをサイドバーに表示します。 |
| Toggle Pin Tab | Unbound | Unbound | アクティブなタブのピン留めを切り替えます。 |

### ナビゲーション {#navigation}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Go Back | `⌘[`、`⌘←`、`⌃-`、または`BrowserBack` | `Alt+←`または`BrowserBack` | 移動したタブ、ワークスペース、タブ内の場所の履歴を1つ前に戻ります。macOSでは、`⌘←`はテキスト入力欄、エディター、ターミナル以外の場所で機能します。 |
| Go Forward | `⌘]`、`⌘→`、`⌃⇧-`、または`BrowserForward` | `Alt+→`または`BrowserForward` | ナビゲーション履歴を1つ先に進みます。macOSでは、`⌘→`はテキスト入力欄、エディター、ターミナル以外の場所で機能します。 |
| Show Navigation History… | Unbound | Unbound | ナビゲーション履歴の一覧を開きます。マウスで開く場合は、タイトルバーの**Go Back**または**Go Forward**を右クリックまたは長押しします。 |

`BrowserBack`と`BrowserForward`は、FirefoxでLeapMuxを使用している場合を除き、すべての環境で機能します。マウスの戻るボタンと進むボタンは、すべてのプラットフォームで機能します。WindowsとLinuxでは、ターミナルにフォーカスがあると、`Ctrl+[`と`Ctrl+]`がターミナルに渡されます。ナビゲーション履歴で復元される内容については、「[履歴を戻る・進む](/docs/workspace/tabs/#navigate-back-and-forward)」を参照してください。

### ランチャー {#launcher}

これらのキーは、ランチャー（エージェント、ターミナル、ブラウザータブ、またはコンピュータータブを開くためのフォーム）で機能します。

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| タブを開く | `⌘Enter` | `Ctrl+Enter` | |
| ランチャーを開いたままタブを開く | `⌥⌘Enter` | `Ctrl+Alt+Enter` | エージェントとターミナルで使用できます。タブはバックグラウンドで開きます。 |
| ターミナルの最初のコマンドで改行する | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R`または`F5` | `Ctrl+R`または`F5` | マシン、エージェント、モデル、ブランチ、ファイルの情報を更新します。 |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | 小さいタイルのランチャーを大きく表示します。 |
| ランチャーを閉じる | `Esc` | `Esc` | 何かを入力していた場合、LeapMuxは数秒間**Undo**を表示します。 |

### レイアウトと表示 {#layout-and-view}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | 上下の2行に分割します。 |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | 左右の2列に分割します。 |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | 作業中のエージェント、対応が必要な項目、アクティビティの集計を表示します。 |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | エージェントとターミナルのタブで使用できます。 |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | エージェントとターミナルのタブで使用できます。 |

### タブバーとワークスペースの一覧 {#tab-bar-and-workspace-list}

これらのキーは、タブバー、または左サイドバーの行にフォーカスがあるときに機能します。これらのキーは変更できません。

| フォーカスの位置 | キー | 機能 |
| --- | --- | --- |
| タブ | `←`、`→`、`Home`、`End` | フォーカスを別のタブに移動します。`Enter`を押すと、そのタブが開きます。 |
| タブ | `Delete` | タブを閉じます。 |
| ワークスペース | `Space`、`→`、`←` | タブの一覧を開閉します。 |
| サイドバーのワークスペース、チェックアウト、フォルダー、またはタブ | `⌥↑` / `Alt+↑`、`⌥↓` / `Alt+↓` | [手動の並び順](/docs/workspace/workspaces/#arrange-the-rows)で、行を1つ上または下に移動します。 |
| ワークスペース | `F2` | ワークスペースの名前を変更します。 |
| ワークスペース | `Shift+F10` | ワークスペースのメニューを開きます。 |

### ファイル {#files}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R`または`F5` | `Ctrl+R`または`F5` | ブラウザータブにフォーカスがあると、これらのキーはブラウザータブに渡されます。ターミナルにフォーカスがあると、`F5`がターミナルに渡され、WindowsとLinuxでは`Ctrl+R`も渡されます。 |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | ドットで始まるファイルを表示または非表示にします。 |

### チャット {#chat}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | チャットやエージェントタブの下書きで[ピッカー](/docs/agents/chat/#send-a-message)を開きます。コマンドパレットで**Insert Emoji**を選択するか、スラッシュコマンドの補完候補から`/emoji`を選択しても開けます。 |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | **Unicode**を選択した状態で同じピッカーを開きます。コマンドパレットで**Insert Unicode Character**を選択するか、スラッシュコマンドの補完候補から`/unicode`を選択しても開けます。 |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | コンポーザーが空のときだけ機能します。 |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | 対応を待っているターン、停止されたターン、または失敗したターンです。 |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | チャット内で移動を始める前にいた場所に戻ります。 |
| Send Message | Unbound | Unbound | メッセージを送信するキーを、もう1つ追加します。 |

### ターミナル {#terminal}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | macOSは``⌘` ``をウィンドウの切り替えに使用するため、macOSでもControlを使用します。 |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | ターミナルのFindバーを開きます。WindowsとLinuxでは、`Ctrl+F`はそのままシェルに渡されます。 |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | ターミナルで実行中のプログラムに`Ctrl+K`を送ります。macOSでは`Ctrl+K`を直接押してください。 |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### ブラウザータブ {#browser-tabs}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | フォーカスのあるブラウザータブで、要素選択モードをオンまたはオフにします。 |

### コンピュータータブ {#computer-tabs}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | フォーカスのある[コンピュータータブ](/docs/workspace/computer/)で、Point & Askをオンまたはオフにします。 |

### LeapMux Desktop {#leapmux-desktop}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [タブのフォルダーをエディターで開きます](/docs/preferences/settings/#open-a-folder-in-your-editor)。 |
| Zoom In | `⌘=`または`⌘Num+` | `Ctrl+=`または`Ctrl+Num+` | |
| Zoom Out | `⌘-`または`⌘Num-` | `Ctrl+-`または`Ctrl+Num-` | |
| Actual Size | `⌘0`または`⌘Num0` | `Ctrl+0`または`Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I`または`F12` | `Ctrl+Alt+I`または`F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### コンポーザーでのテキスト編集 {#text-editing-in-the-composer}

これらのキーは変更できません。

| カーソルの位置 | キー | 機能 |
| --- | --- | --- |
| 任意のテキスト | `⌘E` / `Ctrl+E` | インラインコードをオンまたはオフにします。 |
| テキストを選択しているとき、またはリンク内にカーソルがあるとき | `⇧⌘K` / `Ctrl+Shift+K` | 選択したテキストにリンクを追加するか、現在のリンクを編集します。 |
| インラインコードの境界 | `←`、`→` | カーソルをコードの中または外に移動します。カーソルの位置で、コードの中と外のどちらに入力されるかがわかります。 |
| 任意のテキスト | `Shift+Tab` | エージェントが対応している場合に、Planモードをオンまたはオフにします。 |
| 入力したばかりの書式（太字やリンクなど）の末尾 | `Backspace`、または`⌘Z` / `Ctrl+Z` | 書式を取り消し、入力した文字に戻します。 |
| 開いている自動補完ポップアップ（`/`、`$`、`@`、`:`、`&`） | `↑`、`↓`、`Tab`、`Enter`、`Esc` | 候補間を移動したり、選択中の項目を確定したり、ポップアップを閉じたりします。`/model opus`などのエージェントの設定は、選択するとすぐに適用されます。 |
| カテゴリーのタブがあるメンションのポップアップ、または絵文字のポップアップ | `⌥←`、`⌥→` / `Alt+←`、`Alt+→` | メンションのカテゴリーまたは絵文字の肌の色を切り替えます。 |
| コンポーザーで選択したメンション | `Shift+F10` | 選択したメンションで使える操作を表示します。 |
| 自動置換された絵文字（`:laugh:`）またはHTMLエンティティ（`&middot;`）の直後 | `Backspace` | 元のショートコードまたはエンティティのテキストを1回の操作で復元します。 |
| リスト項目、引用、またはコードブロック | `Tab` | インデントを1段階増やします。 |
| リスト項目または引用の先頭 | `Backspace` | インデントを1段階減らします。 |
| 見出し | `Tab` | 見出しを1段階小さくします。 |
| 見出しの先頭 | `Backspace` | 見出しを1段階大きくします。レベル1の見出しは、通常の段落になります。 |
| 表 | `Tab` | 次のセルに移動します。最後のセルでは、行を追加します。 |
| 空のリスト項目 | `Enter` | 項目を1段階外側に移動します。リストの途中にある場合は、リストが2つに分かれます。 |
| コードブロックの最初または最後の行、または表の最初または最後の行 | `↑`、`↓` | カーソルを上または下のテキストに移動します。そこにテキストを入力できる行がない場合は、1行追加します。この行は、空のままにすると消えます。 |
| 空のコードブロック | `Backspace` | ブロックを通常の段落に変換します。 |

絵文字や文字の候補（`:`と`&`）を確定するには、`↑`または`↓`を押してから`Enter`を押してください。それ以外の場合、`Enter`は通常どおりに動作します。

## ショートカットを変更する {#change-a-shortcut}

1. **Preferences → Keyboard Shortcuts**を開きます。
2. コマンドの行を見つけ、**Binding**列のキーをクリックします。ボタンに**Press Keys…**\ と表示されます。
3. 新しいキーの組み合わせを押します。取り消すには、`Esc`を押します。

LeapMuxは、新しいショートカットをすぐに保存し、アカウントのすべてのデバイスに適用します。**Source**列の表示は、「Default」から「Custom」に変わります。

{{< screenshot src="preferences-keyboard-shortcuts" alt="PreferencesのKeyboard Shortcutsカテゴリーにある、Command、Binding、Sourceの各列の表" caption="Binding列のキーをクリックすると変更、横の×をクリックすると削除、+をクリックすると別のキーの追加ができます。" >}}

- **2つ目のキーを追加する場合:** 最後のキーの後ろにある\ **+**\ をクリックし、新しい組み合わせを押してください。コマンドのほかのキーは維持されます。
- **コマンドに2つのキーがある場合:** キーごとに別々のボタンがあります。新しいキーで置き換えられるのは、クリックしたキーだけです。
- **キーを削除する場合:** キーの横にある\ **×**\ をクリックしてください。コマンドのほかのキーは残ります。キーのないコマンドには、「Unbound」と表示されます。もう一度キーを割り当てるには、そのボタンをクリックしてください。
- **元に戻す場合:** その行の**Reset**をクリックしてください。コマンドのキーが、すべてデフォルトに戻ります。
- **別のコマンドが同じ組み合わせを使用している場合:** LeapMuxは、その組み合わせを拒否し、該当するコマンドを表示します。ただし、両方のコマンドの[条件](#limit-a-shortcut-to-one-situation)が同じ場合に限ります。条件が異なる場合、LeapMuxは組み合わせを受け入れますが、そのキーが別のコマンドを実行することがあります。この場合は、別の組み合わせを選択してください。
- **組み合わせに`⌘`、`Ctrl`、`⌥` / `Alt`、`⇧`のいずれも含まれない場合:** カーソルがテキスト入力欄にある間は機能しません。`F1`～`F12`のキーは、テキスト入力欄でも常に機能します。

## 2つのキーを順に押すショートカットや、条件を設定する {#use-two-keys-in-sequence-or-set-a-condition}

Preferencesの表で記録できるのは、キーごとに1つの組み合わせです。2つのキーを順に押すシーケンスをコマンドに割り当てる場合や、[ショートカットを1つの状況に限定する](#limit-a-shortcut-to-one-situation)場合は、[`leapmux`コマンド](/docs/cli/cli-guide/)で`keybindings`の設定を書き込んでください。

{{< callout type="warning" >}}
`settings set`は、カスタムショートカットの一覧全体を置き換えます。先に`leapmux settings get keybindings --json`を実行し、残したいエントリをすべてコピーしてください。
{{< /callout >}}

次の例は、1つ目のコマンドにシーケンスを割り当て、2つ目のコマンドに2つ目のキーを追加し、3つ目のコマンドのキーを削除します。

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command`は、[下の表](#command-ids)にあるIDです。
- `key`には、組み合わせを指定します。`$mod`は、macOSではCommand、WindowsとLinuxではCtrlです。シーケンスの2つのステップは、スペースで区切ります。2つ目のステップのキーは、1秒以内に押してください。
- コマンドのエントリは、そのコマンドのすべてのデフォルトのキーを置き換えます。残したいデフォルトのキーも含めて、コマンドに必要なキーごとに1つのエントリを書いてください。`key`が空のエントリを1つ書くと、コマンドのキーがなくなります。

アルファベットは小文字で書き、次のキーは名前で書いてください。`Comma`、`Backslash`、`BracketLeft`、`BracketRight`、`ArrowUp`、`PageUp`、テンキーの数字を表す`Numpad0`、`Esc`の下にあるキーを表す`grave`です。一覧に保存できるエントリは、最大200件です。LeapMuxは、`Escape`のエントリを無視します。

### ショートカットを1つの状況に限定する {#limit-a-shortcut-to-one-situation}

エントリの`when`には、`"when": "activeTabType == \"terminal\" && !dialogOpen"`のような条件を指定できます。`when`がない場合、エントリは、そのコマンドのデフォルトの条件を使用します。`&&`、`||`、`!`、`==`、`!=`と、括弧を使用できます。

| 名前 | 値 |
| --- | --- |
| `activeTabType` | `"agent"`、`"terminal"`、`"browser"`、`"computer"`、`"file"`、`"image"`、`"artifact"`、`"artifact-group"`、`"artifacts"`、または`"usage"` |
| `platform` | `"mac"`、`"windows"`、または`"linux"` |
| `isDesktop` | LeapMux Desktopで使用している場合にtrue |
| `dialogOpen` | ダイアログが開いている間はtrue |
| `sidebarVisible` | 左サイドバーが開いている間はtrue |
| `draftTabActive` | 現在のタブがランチャーである間はtrue |
| `launcherExpandable` | ランチャーを大きい表示に切り替えられる間はtrue |
| `inputFocused` | カーソルがいずれかのテキスト入力欄にある間はtrue |
| `editorFocused` | カーソルがMarkdownエディターにある間はtrue |
| `chatInputFocused` | カーソルがコンポーザーにある間はtrue |
| `chatInputEmpty` | コンポーザーが空の間はtrue |
| `terminalFocused` | ターミナルにフォーカスがある間はtrue |
| `browserFocused` | ブラウザータブのページにフォーカスがある間はtrue |
| `browserPaneFocused` | ツールバーなど、ブラウザータブのいずれかの部分にフォーカスがある間はtrue |
| `computerPaneFocused` | ツールバーなど、コンピュータータブのいずれかの部分にフォーカスがある間はtrue |

### コマンドID {#command-ids}

| グループ | ID |
| --- | --- |
| アプリとワークスペース | `app.openPreferences`、`app.openUsage`、`app.commandPalette`、`app.openGlobalSearch`、`app.findInPane`、`app.searchNextResult`、`app.searchPreviousResult`、`app.newWorkspace`、`app.newScratchAgent`、`app.newScratchTerminal`、`app.newAutomation` |
| タブ | `app.newAgent`、`app.newTerminal`、`app.configureBrowserTab`、`app.configureComputerTab`、`app.closeActiveTab`、`app.reopenClosedTab`、`app.switchToTab1`～`app.switchToTab9`、`app.previousTab`、`app.nextTab`、`app.nextAttentionTab`、`app.toggleFloatingTab`、`app.locateActiveTab`、`app.togglePinTab` |
| ナビゲーション | `app.goBack`、`app.goForward`、`app.showNavigationHistory` |
| ランチャー | `app.refreshNewTab`、`app.toggleLauncherFullView` |
| レイアウトと表示 | `app.splitTileHorizontal`、`app.splitTileVertical`、`app.toggleLeftSidebar`、`app.toggleRightSidebar`、`app.scrollActiveTabPageUp`、`app.scrollActiveTabPageDown` |
| ファイル | `app.refreshDirectoryTree`、`app.toggleHiddenFiles` |
| チャット | `chat.insertEmoji`、`chat.insertUnicode`、`chat.sendMessage`、`chat.advanceInputQueue`、`chat.previousPrompt`、`chat.nextPrompt`、`chat.previousAttention`、`chat.nextAttention`、`chat.nextError`、`chat.toggleOutline`、`chat.navigateBack` |
| ターミナル | `terminal.toggleQuake`、`terminal.openQuake`、`terminal.closeQuake`、`terminal.find`、`terminal.sendCtrlK`、`terminal.lineStart`、`terminal.lineEnd`、`terminal.wordLeft`、`terminal.wordRight` |
| ブラウザータブ | `browser.selectElement` |
| コンピュータータブ | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`、`app.zoomInWebview`、`app.zoomOutWebview`、`app.resetWebviewZoom`、`app.openWebInspector`、`app.quit` |

## ショートカットが機能しない場合や、意図せず実行される場合 {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **Webブラウザーがキーを処理した:** 「[Webブラウザー自体が使用するキー](#keys-that-a-web-browser-keeps-for-itself)」を参照してください。
- **`AltGr`を押した:** `AltGr`は`€`などの文字を入力するキーであるため、LeapMuxはこのキーでショートカットを実行しません。`Ctrl+Alt`を使うショートカットでは、`Ctrl`と左の`Alt`キーを押してください。
- **IMEで入力している:** 中国語、日本語、韓国語などのテキストを変換している間、LeapMuxはショートカットを実行しません。テキストを確定するための`Enter`で、メッセージが送信されることはありません。

文字または数字を使うショートカットは、キーの位置に基づきます。そのため、どのキーボードレイアウトでも同じ位置で機能します。LeapMuxは、USキーボードでその位置にある文字を表示します。たとえば、フランス語キーボードでは、`A`キーは`Q`と表示されます。

## 関連ページ {#related}

- [環境設定](/docs/preferences/settings/): そのほかのすべての設定の一覧です。
- [メッセージのキューへの追加、予約、実行中のターンへの指示](/docs/agents/input-queue/): エージェントの作業中に送ったメッセージがどうなるかを説明します。
- [ターミナル](/docs/workspace/terminals/): Quakeターミナルについて説明します。
