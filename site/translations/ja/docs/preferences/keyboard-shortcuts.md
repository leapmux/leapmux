---
title: "キーボードショートカット"
description: "macOS、Windows、LinuxでのLeapMuxのショートカット、Webブラウザー自体が使用するキー、メッセージの送信キー、ショートカットの変更方法を説明します。"
type: docs
weight: 2
llms_full: false
source_blob: 0917cef796f3d6d2e5d6997c627295eb400fa31f
---

このページでは、LeapMuxのキーボードショートカットの一覧と、その変更方法を示します。LeapMuxのボタンやメニュー項目にも、現在のショートカットが表示されます。

## 最初に覚えるショートカット {#learn-these-first}

| 操作 | macOS | Windows / Linux |
| --- | --- | --- |
| 新しいエージェントを開く | `⌘N` | `Ctrl+N` |
| 新しいターミナルを開く | `⌘T` | `Ctrl+T` |
| すぐに使えるシェルを、どのタブの上でも開閉する | ``⌃` `` | ``Ctrl+` `` |
| 対応が必要な次のタブに移動する | `⇧⌘A` | `Ctrl+Shift+A` |
| メッセージを送る（エージェントの作業中も同じ） | `⌘Enter` | `Ctrl+Enter` |
| Tileを2列に分割する | `⇧⌘\` | `Ctrl+Shift+\` |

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
| `Ctrl+PageUp`、`Ctrl+PageDown`（WindowsとLinux） | ブラウザーのタブを切り替える | `Ctrl+[`、`Ctrl+]` |

すべてのショートカットを使用するには、次のいずれかの方法を選択してください。

- LeapMux Desktopを使用します。
- ChromeまたはEdgeで、ブラウザーのメニューからLeapMuxをアプリとしてインストールします。インストールしたアプリのウィンドウでは、ブラウザーがこれらのキーをLeapMuxに渡します。
- [コマンドに別のキーを割り当てます](#change-a-shortcut)。

## メッセージを送る {#send-a-message}

composerは、チャットの下にあるメッセージ入力欄です。デフォルトの設定では、次のキーを使用します。

| キー | 機能 |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | メッセージを送信します。エージェントの作業中は、メッセージが実行中のターンに送られます。 |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | メッセージをキューに送ります。エージェントは、実行中のターンの後にメッセージを読みます。 |
| `Enter` | 改行します。 |

composerの\ **+**\ メニューにある2つのスイッチで、これらのキーを変更できます。1つ目は、macOSでは**Send with ⌘⏎**、WindowsとLinuxでは**Send with Ctrl+⏎**\ です。2つ目は**Send and Steer**で、メインのキーで実行中のターンに送るかどうかを決めます。

| Send with ⌘⏎ | Send and Steer | 実行中のターンに送る | キューに送る | 改行 |
| --- | --- | --- | --- | --- |
| オン | オン | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| オン | オフ | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| オフ | オン | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| オフ | オフ | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

**Send**ボタンは、メインのキーと同じ動作をします。

エージェントが、ターンの実行中にメッセージを読めないことがあります。その場合、**Send and Steer**がオンであれば、メッセージはキューで待機します。オフであれば、`⌥` / `Alt`を加えたキーは[**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)と同じ動作をし、エージェントは次にそのメッセージを読みます。

### 待機中のメッセージをすぐに送る {#send-a-waiting-message-now}

composerが空のとき、`⌘Enter` / `Ctrl+Enter`はキューを操作します。一時停止しているキューを再開します。また、エージェントが現在受け取れる最初のメッセージを、実行中のターンに送ります。そのメッセージに**Steer**ではなく[**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)と表示されている場合、このキーはそのボタンと同じ動作をします。

キューが、エージェントへの再サインインを待っている場合は、同じキーで**Recover Login**ダイアログが開きます。このキーを押しても、ダイアログの内容が確定されることはありません。

## すべてのデフォルトのショートカット {#all-default-shortcuts}

以下の操作のうち、**Preferences → Keyboard Shortcuts**の一覧にあるものは、そこに表示される英語の名前で示します。「Unbound」は、その操作にまだキーが割り当てられていないことを意味します。

{{< table-filter placeholder="操作、キー、またはセクションでショートカットを絞り込む…" class="lm-table-filter--shortcuts" >}}

### アプリとworkspace {#app-and-workspaces}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | WindowsとLinuxでは、ターミナルにフォーカスがあると、このキーはターミナルに渡されます。 |
| New Workspace Dialog | `⌥⌘N` | `Ctrl+Alt+N` | |
| メニュー、検索、またはダイアログを閉じる | `Esc` | `Esc` | 一度に1つずつ閉じます。このキーは変更できません。 |

### タブ {#tabs}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | [現在のタブのフォルダー](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)が選択された状態でlauncherを開きます。 |
| New Terminal | `⌘T` | `Ctrl+T` | ターミナル用のlauncherを、同じように開きます。 |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | 新しいブラウザータブのフォームを開きます。 |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T`または`⇧⌘N` | `Ctrl+Shift+T`または`Ctrl+Shift+N` | |
| Switch to Tab 1～9 | `⌘1`～`⌘9` | `Ctrl+1`～`Ctrl+9`、または`Alt+1`～`Alt+9` | 番号は、フォーカスのあるtileでのタブの順番です。テンキーの数字は、ここでは機能しません。 |
| Previous Tab | `⌘[`または`⌘PageUp` | `Ctrl+[`または`Ctrl+PageUp` | |
| Next Tab | `⌘]`または`⌘PageDown` | `Ctrl+]`または`Ctrl+PageDown` | |
| Jump to Next Tab Needing Attention | `⇧⌘A` | `Ctrl+Shift+A` | 対応が必要な次のタブを、すべてのworkspaceから探します。質問と承認リクエストが優先されます。 |
| Toggle Floating Tab | `⇧⌘O` | `Ctrl+Shift+O` | タブをフローティングウィンドウに移動するか、メインウィンドウに戻します。 |
| Locate Active Tab | Unbound | Unbound | 現在のタブをサイドバーに表示します。 |

### Launcher {#launcher}

これらのキーは、launcher（エージェント、ターミナル、またはブラウザータブを開くためのフォーム）で機能します。

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| タブを開く | `⌘Enter` | `Ctrl+Enter` | |
| Launcherを開いたままタブを開く | `⌥⌘Enter` | `Ctrl+Alt+Enter` | エージェントとターミナルで使用できます。タブはバックグラウンドで開きます。 |
| ターミナルの最初のコマンドで改行する | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R`または`F5` | `Ctrl+R`または`F5` | マシン、エージェント、モデル、ブランチ、ファイルの情報を更新します。 |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | 小さいtileのlauncherを大きく表示します。 |
| Launcherを閉じる | `Esc` | `Esc` | 何かを入力していた場合、LeapMuxは数秒間**Undo**を表示します。 |

### レイアウトと表示 {#layout-and-view}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | 上下の2行に分割します。 |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | 左右の2列に分割します。 |
| Toggle Left Sidebar | `⇧⌘[` | `Ctrl+Shift+[` | |
| Toggle Right Sidebar | `⇧⌘]` | `Ctrl+Shift+]` | |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | エージェントとターミナルのタブで使用できます。 |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | エージェントとターミナルのタブで使用できます。 |

### タブバーとworkspaceの一覧 {#tab-bar-and-workspace-list}

これらのキーは、タブバーのタブ、または左サイドバーのworkspaceにフォーカスがあるときに機能します。これらのキーは変更できません。

| フォーカスの位置 | キー | 機能 |
| --- | --- | --- |
| タブ | `←`、`→`、`Home`、`End` | フォーカスを別のタブに移動します。`Enter`を押すと、そのタブが開きます。 |
| タブ | `Delete` | タブを閉じます。 |
| Workspace | `Space`、`→`、`←` | タブの一覧を開閉します。 |
| Workspace | `F2` | Workspaceの名前を変更します。 |
| Workspace | `Shift+F10` | Workspaceのメニューを開きます。 |

### ファイル {#files}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R`または`F5` | `Ctrl+R`または`F5` | ブラウザータブにフォーカスがあると、これらのキーはブラウザータブに渡されます。ターミナルにフォーカスがあると、`F5`がターミナルに渡され、WindowsとLinuxでは`Ctrl+R`も渡されます。 |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | ドットで始まるファイルを表示または非表示にします。 |

### チャット {#chat}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Composerが空のときだけ機能します。 |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | 対応を待っているターン、停止されたターン、または失敗したターンです。 |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌥⌘O` | `Ctrl+Alt+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | 直前の移動元の場所に戻ります。 |
| Send Message | Unbound | Unbound | メッセージを送信するキーを、もう1つ追加します。 |

### ターミナル {#terminal}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | macOSは``⌘` ``をウィンドウの切り替えに使用するため、macOSでもControlを使用します。 |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### ブラウザータブ {#browser-tabs}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | フォーカスのあるブラウザータブで、要素選択モードをオンまたはオフにします。 |

### LeapMux Desktop {#leapmux-desktop}

| 操作 | macOS | Windows / Linux | 備考 |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [タブのフォルダーをエディターで開きます](/docs/preferences/settings/#open-a-folder-in-your-editor)。 |
| Zoom In | `⌘=`または`⌘Num+` | `Ctrl+=`または`Ctrl+Num+` | |
| Zoom Out | `⌘-`または`⌘Num-` | `Ctrl+-`または`Ctrl+Num-` | |
| Actual Size | `⌘0`または`⌘Num0` | `Ctrl+0`または`Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I`または`F12` | `Ctrl+Alt+I`または`F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Composerでのテキスト編集 {#text-editing-in-the-composer}

これらのキーは変更できません。

| カーソルの位置 | キー | 機能 |
| --- | --- | --- |
| 任意のテキスト | `⌘E` / `Ctrl+E` | インラインコードをオンまたはオフにします。 |
| リスト項目、引用、またはコードブロック | `Tab`、`Shift+Tab` | インデントを1段階増やすか、減らします。 |
| 見出し | `Tab`、`Shift+Tab` | 見出しを1段階小さくするか、大きくします。 |
| 通常の段落 | `Tab` | 段落を見出しに変換します。 |
| 通常の段落 | `Shift+Tab` | エージェントが対応している場合に、Planモードをオンまたはオフにします。 |
| 引用の先頭 | `Backspace` | 引用を解除し、テキストを残します。 |
| 空のコードブロック | `Backspace` | ブロックを通常の段落に変換します。 |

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
  { "command": "app.toggleHiddenFiles", "key": "$mod+k $mod+h" },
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

エントリの`when`には、`"when": "activeTabType == \"terminal\" && !dialogOpen"`のような条件を指定できます。`when`がない場合、エントリは、そのコマンドの最初のデフォルトのキーの条件を使用します。`&&`、`||`、`!`、`==`、`!=`と、括弧を使用できます。

| 名前 | 値 |
| --- | --- |
| `activeTabType` | `"agent"`、`"terminal"`、`"browser"`、`"file"`、`"image"`、`"artifact"`、`"artifacts"`、または`"usage"` |
| `platform` | `"mac"`、`"windows"`、または`"linux"` |
| `isDesktop` | LeapMux Desktopで使用している場合にtrue |
| `dialogOpen` | ダイアログが開いている間はtrue |
| `sidebarVisible` | 左サイドバーが開いている間はtrue |
| `draftTabActive` | 現在のタブがlauncherである間はtrue |
| `launcherExpandable` | Launcherを大きい表示に切り替えられる間はtrue |
| `inputFocused` | カーソルがいずれかのテキスト入力欄にある間はtrue |
| `editorFocused` | カーソルがMarkdownエディターにある間はtrue |
| `chatInputFocused` | カーソルがcomposerにある間はtrue |
| `chatInputEmpty` | Composerが空の間はtrue |
| `terminalFocused` | ターミナルにフォーカスがある間はtrue |
| `browserFocused` | ブラウザータブのページにフォーカスがある間はtrue |
| `browserPaneFocused` | ツールバーなど、ブラウザータブのいずれかの部分にフォーカスがある間はtrue |

### コマンドID {#command-ids}

| グループ | ID |
| --- | --- |
| アプリとworkspace | `app.openPreferences`、`app.openUsage`、`app.newWorkspaceDialog` |
| タブ | `app.newAgent`、`app.newTerminal`、`app.configureBrowserTab`、`app.closeActiveTab`、`app.reopenClosedTab`、`app.switchToTab1`～`app.switchToTab9`、`app.previousTab`、`app.nextTab`、`app.nextAttentionTab`、`app.toggleFloatingTab`、`app.locateActiveTab` |
| Launcher | `app.refreshNewTab`、`app.toggleLauncherFullView` |
| レイアウトと表示 | `app.splitTileHorizontal`、`app.splitTileVertical`、`app.toggleLeftSidebar`、`app.toggleRightSidebar`、`app.scrollActiveTabPageUp`、`app.scrollActiveTabPageDown` |
| ファイル | `app.refreshDirectoryTree`、`app.toggleHiddenFiles` |
| チャット | `chat.sendMessage`、`chat.advanceInputQueue`、`chat.previousPrompt`、`chat.nextPrompt`、`chat.previousAttention`、`chat.nextAttention`、`chat.nextError`、`chat.toggleOutline`、`chat.navigateBack` |
| ターミナル | `terminal.toggleQuake`、`terminal.openQuake`、`terminal.closeQuake`、`terminal.lineStart`、`terminal.lineEnd`、`terminal.wordLeft`、`terminal.wordRight` |
| ブラウザータブ | `browser.selectElement` |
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
