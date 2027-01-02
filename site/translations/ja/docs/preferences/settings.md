---
title: "環境設定"
description: "LeapMuxの環境設定にあるすべての項目について、機能、デフォルト値、アカウント全体に適用されるか1台のデバイスだけに適用されるかを説明します。"
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

LeapMuxの個人用の設定は、すべて**Preferences**にあります。このページでは、設定を変更する方法を説明し、続いて、各設定とそのデフォルト値を示します。

## 環境設定を開いて設定を探す {#open-preferences-and-find-a-setting}

1. `⌘,` / `Ctrl+,`を押します。左上の**Menu**ボタン（☰）をクリックし、**Preferences…**\ を選択して開くこともできます。
2. 左側でカテゴリーを選択します。すべてのカテゴリーを検索するには、`/`を押し、`font`などの単語を入力します。
3. 設定を変更します。LeapMuxは、変更をすぐに適用します。**Save Profile**などの専用のボタンがあるフォームでは、そのボタンをクリックするまで、変更は適用されません。

{{< screenshot src="preferences-dialog" alt="左側に検索ボックスとカテゴリーの一覧、右側にAppearanceの設定が表示されたPreferencesタブ。各設定の名前の横にAccount defaultメニューがある画面" caption="各設定の横にあるメニューは、値が適用される範囲を示します。" >}}

**Preferences**タブは現在のウィンドウに属します。オンラインのWorkerが1つもない場合でも使えます。**Maximize Preferences**をクリックすると、ウィンドウ全体に環境設定が表示されます。続いて**Show Beside Workspace**をクリックすると、環境設定をワークスペースと並べて表示し、設定の効果を確認できます。スマートフォンでは、環境設定が画面全体に表示されます。

## すべてのデバイスで同じ値を使うか、このデバイスだけ別の値にする {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMuxは、ほとんどの設定を、次の2つの場所のいずれかに保存します。以下の表では、「適用範囲」列にその場所を示します。

- **アカウント:** LeapMuxは、値をアカウントに保存します。値は、サインインしたすべてのブラウザーとデスクトップアプリに適用されます。
- **このデバイス:** LeapMuxは、値をこのブラウザー、またはこのコンピューターのLeapMux Desktopに保存します。この値は、ほかのデバイスとは共有されません。

「[使用量（Usage）](#usage)」の最後の2つの設定は異なります。環境設定では各項目の横に**This device**と表示されますが、LeapMuxはこれらの設定をマシンに保存します。

アカウントの設定でも、1台のデバイスだけで別の値を使用できます。

1. 設定の横にある**Account default**をクリックします。
2. **Override on This Device**を選択します。
3. 値を変更します。

設定に、**Overridden on this device**と表示されます。アカウントの値をもう一度使用するには、設定の下にある**Reset**をクリックしてください。

**Account**、**Apps**、**Agents**、**Memory**、**Keyboard Shortcuts**の各カテゴリーは、常にアカウント全体に適用されます。1台のデバイスだけで上書きすることはできません。

ブラウザーのサイトデータを削除すると、そのデバイスの値も削除されます。アカウントの値は残ります。

## アカウントとアプリ（Account、Apps） {#account-and-apps}

**Account**には、プロフィール、メールアドレス、パスワード、パスキーがあります。**Apps**には、アカウントを使用できるプログラムが表示されます。どちらについても、「[アカウントと接続済みアプリ](/docs/preferences/account/)」を参照してください。

## 外観（Appearance） {#appearance}

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Theme** | アカウント | **Default**、**System** | アプリの配色と、表示モード（ライト、ダーク、またはシステムに従う）を設定します。 |
| **Terminal theme** | アカウント | **Default (Dimidium)**、**Dark** | ターミナルの配色を設定します。**Match UI**は、アプリのテーマに従います。 |
| **Syntax theme** | アカウント | **Match UI** | チャット、差分、ファイルにあるコードの配色を設定します。 |
| **Diff view** | アカウント | **Unified** | チャットと、これから開くファイルのタブで、差分を1列（**Unified**）または2列（**Side by side**）で表示します。すでに開いているファイルのタブの表示形式は変わりません。 |
| **Compact indentation** | アカウント | オフ | サイドバーのツリーで、階層ごとの字下げの幅を16ピクセルから8ピクセルに縮め、長いタイトルの表示幅を広げます。 |
| **Custom UI fonts** | アカウント | オフ | アプリに、自分で選んだフォントを使用します。 |
| **UI font stack** | アカウント | 空 | そのフォントの一覧です。**Custom UI fonts**がオンのときに表示されます。 |
| **Custom monospace fonts** | アカウント | オフ | ターミナルとコードに、自分で選んだフォントを使用します。 |
| **Monospace font stack** | アカウント | 空 | そのフォントの一覧です。**Custom monospace fonts**がオンのときに表示されます。 |

LeapMuxは、一覧のフォントのうち、デバイスにある最初のフォントを使用します。一覧での位置を変更するにはフォントをドラッグし、名前を編集するにはフォントをダブルクリックしてください。1つの一覧に追加できるフォントは、最大32個です。

自分で選んだ等幅フォントの次に、LeapMuxは、同梱の**Hack NF**フォントをフォールバックとして使用します。そのため、Nerd Fontのアイコンは、セットアップをしなくても正しく表示されます。

## 通知（Notifications） {#notifications}

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Turn-end sound** | アカウント | **Ding dong** | エージェントがターンを完了したとき、回答待ちになったとき、または終了したときに、音を鳴らします。 |
| **Turn-end volume** | アカウント | 100% | その音の音量を設定します。 |
| **Desktop notifications** | このデバイス | オフ | オペレーティングシステムの通知を表示します。オンにすると、LeapMuxが許可を求めます。 |
| **Web Push** | このデバイス（Workerごと） | オフ | LeapMuxを閉じている間、購読した各Workerから暗号化されたブラウザーのプッシュ通知を直接送信します。 |
| **Messaging channels** | アカウント | なし | Slack、Discord、またはTelegramのボットを接続し、通知を受け取ったり、シークレットを求めない承認リクエストや質問にリモートで回答したりします。 |

音は、毎回鳴るわけではありません。

- 音を鳴らすのは、最後に使用したウィンドウだけです。ほかのデバイスでは鳴りません。
- 音が鳴るのは、最大で1分に1回です。
- エージェントがツールを使用しなかったターンでは、音は鳴りません。サブエージェントとミュート中のタブでも、音は鳴りません。親タブに委任中のタブでは、ターン終了時には鳴らず、親タブが停止するかアイドル状態が続いたために未回答の質問や承認リクエストがユーザーに通知される場合にだけ鳴ります（「[タブの通知](/docs/workspace/tabs/#tab-notifications)」を参照してください）。

**Desktop notifications**がオンの場合、次の2つが通知として表示されます。

- ターミナルのアラート（OSC 9、777、または99）は、そのターミナルが画面に表示されておらず、通知モードが**Normal**のときに通知されます。ターミナルのベルは通知されません。
- `leapmux notify`コマンドのメッセージは、LeapMuxのウィンドウが隠れているときに通知されます。ただし、送信元のタブが**Muted**の場合は通知されません。

**Desktop notifications**がオフの場合、LeapMuxは、これらのメッセージを自身のウィンドウに表示します。

Workerで**Web Push**をオンにすると、そのデバイスでLeapMuxを閉じているときでも、承認リクエスト、質問、オートメーションの失敗、ターンエラー、または`leapmux notify`が発生するたびに、そのWorkerがRFC 8291で暗号化したプッシュ通知をブラウザーのプッシュサービスへ直接送信します。プッシュ通知をクリックすると、該当するLeapMuxのタブが前面に表示されるか、開きます。Workerごとの購読と解除は**Preferences → Notifications**で行えます。購読の一覧表示、テスト、削除は、`leapmux notification push list`、`test`、`remove`でも行えます。

**Messaging channels**では、暗号化されたチャンネル設定がアカウント内のすべてのWorkerで共有されます。**Add Channel…**\ をクリックし、Slack（`xoxb-`と`xapp-`のトークンを使うSocket Mode）、Discord（Gatewayのボットトークン）、またはTelegram（ロングポーリングのボットトークンとチャットID）を接続してください。そのうえで、チャンネルへ送るイベントを選択し、承認リクエストを承認または拒否できるプラットフォームのユーザーIDを指定してください。各チャンネルでHubの有効なリスナーリースを保持するのは、一度に1台のオンラインのWorkerだけです。任意で設定した**Preferred listener Worker**がオンラインのときはそのWorkerが使われ、切断されると別のWorkerへ自動的にフェイルオーバーします。シークレットを求めるリクエストでは、承認や拒否のボタンは付かず、リンクだけが送信されます。チャンネルの管理はアプリで行うか、`leapmux notification channel list`、`create`、`update`、`test`、`delete`で行ってください。

{{< screenshot src="preferences-notifications" alt="PreferencesのNotificationsパネル。Turn-end sound、Desktop notifications、WorkerごとのWeb Pushの購読、アカウント全体のMessaging channelsを表示した画面" caption="WorkerごとのWeb Pushの購読と、アカウント全体のSlack、Discord、またはTelegramのメッセージングチャンネルを設定できます。" >}}

## チャットとコンポーザー（Chat & Composer） {#chat--composer}

コンポーザーは、チャットの下にあるメッセージ入力欄です。

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Expand agent thoughts** | アカウント | オン | エージェントの思考を、折りたたまずに、開いた状態で表示します。 |
| **Show hidden messages** | アカウント | オフ | LeapMuxが通常は表示しない内部メッセージを表示します。 |
| **Enter key behavior** | このデバイス | `⌘Enter` / `Ctrl+Enter`で送信 | メッセージを送信するキーを選択します。 |
| **Send and steer** | アカウント | オン | メッセージを、キューではなく、実行中のターンに送ります。 |
| **Composer status bar** | アカウント | オン | コンポーザーの下に、ブランチ、モデル、推論強度、モードを表示します。 |

選択した設定ごとの各キーの機能については、「[キーボードショートカット](/docs/preferences/keyboard-shortcuts/#send-a-message)」を参照してください。

これらの設定は、実際に使用する場所でも変更できます。

- **Expand Agent Thoughts**と**Show Hidden Messages**は、タブバーにあります。新しいタブを開くボタンの横にある矢印（**More Options**）をクリックし、**Advanced**の下を確認してください。
- ほかの3つは、コンポーザーの\ **+**\ メニューにあります。このメニューでは、**Enter key behavior**は、macOSでは**Send with ⌘⏎**、WindowsとLinuxでは**Send with Ctrl+⏎**\ と表示されます。**Composer status bar**は、**Show Status Bar**と表示されます。

## エージェント（Agents） {#agents}

このカテゴリーでは、新しいエージェントのデフォルトのエージェント、モデル、推論強度、権限を設定し、自分の各マシンで各コーディングエージェントが起動できるかどうかを確認します。

{{< screenshot src="preferences-agents" alt="PreferencesのAgentsパネル。上部にLaunch defaults（New agent tabs、Agents that an agent opens、New automationsの行）があり、その下にAgents on your Workersとしてオンラインのマシンとオフラインのマシンを表示した画面" caption="上部で起動時のデフォルトを設定し、下部でオンラインのマシンを展開してインストール済みのエージェントを確認できます。" >}}

### 起動時のデフォルト {#launch-defaults}

**Launch defaults**では、すべてのマシンにおける新しいエージェントの起動時のエージェント、モデル、推論強度、権限を設定します。これらの値はアカウントの共有ストアに各マシンが保存するため、変更するには1台以上のマシンがオンラインである必要があります。「[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)」を参照してください。

| 設定 | デフォルト | 機能 |
| --- | --- | --- |
| **New agent tabs** | **Smart**の権限 | ランチャーまたは`leapmux agent open`で開くエージェントのデフォルトのエージェント、モデル、推論強度、権限を設定します。 |
| **Agents that an agent opens** | **Smart**の権限 | 別のエージェントが開く子エージェントとレビュアーのデフォルトを設定します。 |
| **New automations** | **Smart**の権限 | **New Automation**フォームのエージェント、モデル、推論強度、権限をあらかじめ入力します。既存のオートメーションは変わりません。 |

各行では、任意のエージェントとモデルの選択コントロール、任意の推論強度チップ（エージェントを選ぶと有効になります）、および**Agent’s Default**、**Smart**、または**Bypass**の権限を設定できます。2台以上のマシンがオンラインの場合、**Models from**を使うと別のマシンのモデルを確認できます。**Smart**モードがないプログラムは、**Smart**を選択すると独自のデフォルトモードで起動します。

### Worker上のエージェント（Agents on your Workers） {#agents-on-your-workers}

- オンラインのマシンを展開してインストール済みのエージェントを確認するか、**Check All**をクリックしてすべてのオンラインのマシンを確認してください。
- 各エージェントの行には、準備状態、バージョン、シェルのエイリアスまたは実行ファイルのパス、サインイン状態、関連する環境変数、利用可能なモデルが表示され、起動を妨げる問題がある場合はヒントも表示されます。
- エージェントへのサインインが必要な場合は、そのエージェントのコマンドの横にある**Run in Terminal**をクリックして、そのWorkerでエージェントのプログラムを起動してください。ターミナルは環境設定の横のフローティングウィンドウに開き、コマンドが終了すると状態が自動的に再チェックされます。
- チェックを再実行するには、マシンまたは1つのエージェントで**Check Again**をクリックしてください。機密情報をマスクしてマシン名を除いたレポートをコピーするには、**Copy Report**をクリックしてください。

チェックでは、モデルにメッセージを送信せずに、各エージェントのプログラムを起動してから再び停止します。Hermesのチェックではゲートウェイが起動することがあり、起動したゲートウェイはそのまま動作し続けます。

## 共有メモリ（Memory） {#memory}

エージェントの[共有メモリ](/docs/workspace/shared-memory/)に関する設定です。これらの設定は自分のマシンに保存されるため、変更するには、1台以上のマシンがオンラインである必要があります。設定は、アカウント全体に適用されます。

| 設定 | デフォルト | 機能 |
| --- | --- | --- |
| **Shared memory** | オフ | LeapMuxのエージェントに、1つのメモリを共有させます。オンにすると、LeapMuxでは、Claude Code、Codex、Muse Codeが独自のメモリを使わずに起動します。 |
| **Agent memories** | | エージェントのプログラムがマシンに保存しているメモ、またはエクスポートしたファイルをインポートします。 |
| **Where LeapMux keeps it** | | 各マシンと、そのコピーが最新の状態かどうかを表示します。 |
| **Entries** | | 共有メモリを開きます。 |

## 検索（Search） {#search}

これらのコントロールでは、自分の各Workerにあるローカルの[検索インデックス](/docs/workspace/search/)を管理します。各Workerは、再構築可能な独自のインデックスファイルを保存し、独自のクォータを適用します。

| コントロール | デフォルト | 機能 |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | そのWorkerでインデックス化されたチャットとアーティファクトの最大ディスク容量を設定します。 |
| **Code (MiB)** | 1024 MiB | そのWorkerでインデックス化されたワークスペースのコードルートの最大ディスク容量を設定します。 |
| **Save Quotas** | | そのWorkerに変更後のディスク容量の上限を適用します。 |
| **Pause Indexing** / **Resume Indexing** | 動作中 | そのWorkerでのバックグラウンドのインデックス作成を一時停止または再開します。一時停止中も、削除されたデータの消去は引き続き行われます。 |
| **Rebuild Index** | | 元のデータから、Workerのドキュメントインデックスとコードインデックスを再構築します。 |
| **Forget** | | インデックス化されたコードルートを1つ取り除き、そのWorker上のキャッシュ済みコードエントリーを削除します。 |
| **Clear Search Data…** | | 確認を求めたうえで、そのWorker上のインデックス化された検索データをすべて削除します。 |

## 開発者ツール（Developer Tools） {#developer-tools}

このカテゴリーでは、自分の各マシンに次の2つをインストールします。

- **Terminal:** 自分のターミナルで使用する、`leapmux`コマンドとシェルの補完です。LeapMuxのターミナルでは、このスイッチがオフでもコマンドを使用できます。
- **Coding agents:** エージェントにLeapMuxの使い方を教える、[Agent Skills](/docs/cli/agent-skills/)です。LeapMuxのタブでも、自分のターミナルでも機能します。

アカウントの設定では、**Show setup reminders**はデフォルトでオンです。接続中のマシンで開発者ツールのセットアップや修復が必要になると、LeapMuxはバナーを表示します。バナーの×をクリックすると、リマインダーを一時停止したり、オフにしたりできます。

**Review…**\ を選択するか、バナーを閉じる操作を確定すると、同じアカウントで接続中のほかのブラウザーやデスクトップアプリでも、表示中のバナーが閉じます。ほかのデバイスの個別設定は変わりません。新しいセッションが始まると、LeapMuxはリマインダーが必要かどうかを再び確認します。

- **Remind Me Later**を選択すると、このデバイスでは24時間、バナーが非表示になります。ページを再読み込みしたり、アプリを再起動したりしても、24時間が経過するまで非表示のままです。スイッチの設定は変わりません。
- **Turn Off on This Device**を選択すると、このデバイスだけでリマインダーがオフになります。
- **Turn Off for Account**を選択すると、アカウントのデフォルト値が変更され、このデバイスの個別設定が解除されます。他のデバイスの個別設定はそのまま残ります。

リマインダーをオフにした後で再び表示するには、**Show setup reminders**をオンに戻してください。

接続中のWorkerを展開し、`leapmux setup`の横にある**Run in Terminal**をクリックして、そのマシンの変更内容を確認してください。ターミナルは環境設定の横のフローティングウィンドウに開き、コマンドが終了すると状態が自動的に再チェックされます。

**Developer Tools**の横にある点は、マシンに修復が必要なものがあることを示します。カテゴリーを開いて確認してください。セットアップと修復については、「[開発者ツールをセットアップする](/docs/cli/developer-tools/)」を参照してください。

## ターミナル（Terminal） {#terminal}

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Terminal font size** | アカウント | 14 px | すべてのターミナルの文字サイズを、6～100 pxの範囲で設定します。 |
| **Terminal background opacity** | アカウント | 0.9 | 背景の不透明度を、0.05～1の範囲で設定します。文字は不透明のままです。 |
| **See-through terminals** | アカウント | オン | LeapMuxの背後にあるウィンドウと壁紙が、ターミナルのタブに透けて見えるようにします。LeapMux Desktop専用です。 |
| **Quake terminal position** | アカウント | **Top** | Quakeターミナルをどの端から開くかを設定します。 |
| **Quake terminal size** | アカウント | 65% | Quakeターミナルが中央の領域を覆う割合を、20%～100%の範囲で設定します。 |
| **Quake terminal animation** | アカウント | 200 ms | 開閉にかかる時間を、0～2000 msの範囲で設定します。 |
| **Terminal renderer** | このデバイス | **Auto** | アプリがターミナルの文字を描画する方法を選択します。GPUを使用する方法（**WebGL**）と、ページのテキストとして描画する方法（**DOM**）があります。 |

**See-through terminals**がオンの場合、ターミナルのタブの背後がどの程度透けて見えるかは、**Terminal background opacity**で決まります。値を下げるほど背後がよく見え、1にすると背景が不透明になります。ステータスラインや差分の背景色など、プログラムが文字に付けた背景色は、不透明のままです。Webブラウザーはウィンドウの背後にあるものを表示できないため、この設定はLeapMux Desktopだけに表示されます。Linuxでは、Waylandを使用している場合に表示されます。X11では、LeapMux Desktopの起動時にコンポジターが動作している場合に限り表示されます。コンポジターは、複数のウィンドウを1つの画面に合成するプログラムです。

[Quakeターミナル](/docs/workspace/terminals/)は、``⌃` `` / ``Ctrl+` ``で、どのタブの上でも開閉できるシェルです。システムで視覚効果を減らすように設定している場合は、アニメーションなしで開きます。

**Auto**は、WebGLを使用します。ただし、LinuxのLeapMux Desktopでは、DOMを使用します。変更は、ターミナルを開くときに適用されます。すでに開いているターミナルに適用するには、ページを再読み込みしてください。

## デスクトップ（Desktop） {#desktop}

このカテゴリーは、LeapMux Desktopだけに表示されます。

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Menu bar icon**（macOS）、**Tray icon**（WindowsとLinux） | アカウント | オフ | アイコンを表示し、ウィンドウが開いていないときもLeapMuxを使用できる状態に保ちます。 |
| **When you close the window** | アカウント | **Hide to the menu bar**または**Hide to the tray** | ウィンドウを隠すか、LeapMuxを終了します。アイコンがオンのときに表示されます。 |
| **When you minimize the window** | アカウント | **Keep in the Dock**または**Keep in the taskbar** | ウィンドウの移動先を選択します。アイコンがオンのときに表示されます。 |
| **Start at login** | アカウント | オフ | コンピューターにログインしたときに、LeapMuxを起動します。 |
| **Window at login** | アカウント | **Show the window** | ログイン時の自動起動で、ウィンドウを表示するか、隠すかを設定します。アイコンがオフの場合、隠す設定にしてもウィンドウは最小化された状態で開きます。**Start at login**がオンのときに表示されます。 |
| **Run local Worker on this device** | このデバイス | オフ | リモートのHubを使用している間、このコンピューターでエージェントとターミナルを実行します。Distributedモードだけに表示されます。 |
| **Let agents on your other machines use this computer** | このデバイス | オン | 同じアカウントのほかのマシンにあるエージェントとターミナルに、このコンピューターのローカルのWorkerの使用を許可します。Distributedモードだけに表示されます。 |
| **Interactive SSH authentication** | このデバイス | オン | LeapMuxが、パスフレーズ、パスワード、セキュリティキーを求めることを許可します。 |

{{< callout type="warning" >}}
アイコンがオフの状態でウィンドウを閉じると、LeapMuxが終了します。その場合、LeapMux Desktopがこのコンピューターで実行しているエージェントとターミナルも停止します。「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。
{{< /callout >}}

### リモートのHubを使用しながら、このコンピューターでエージェントを実行する {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Workerは、マシンでエージェントとターミナルを実行するプログラムです。Distributedモードでは、LeapMux Desktopは別のマシンのHubに接続し、自身ではエージェントを実行しません。このコンピューターも使用するには、次の手順に従ってください。

1. **Preferences → Desktop**を開きます。
2. **Run local Worker on this device**をオンにします。LeapMuxが、先に[本人確認](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)を求めることがあります。
3. macOSでローカルのWorkerが保護されたフォルダーにアクセスする必要がある場合は、**Open Settings**をクリックし、**LeapMux Desktop**に[フルディスクアクセス（Full Disk Access）を許可](/docs/getting-started/operating-system-permissions/#full-disk-access)します。その後、LeapMux Desktopを終了し、もう一度開きます。

Workerが接続されたかどうかは、スイッチの横の状態表示でわかります。接続されると、このコンピューターが、サイドバーの**Workers**セクションに表示されます。

ローカルのWorkerは、スイッチをオフにしたとき、サインアウトしたとき、モードを切り替えたとき、またはLeapMux Desktopを終了したときに停止します。エージェントまたはターミナルがまだ動作している場合や、[サイドチャット](/docs/agents/side-chats/)がまだ回答している場合は、LeapMuxが先に確認を求めます。Workerのメニューにある**Stop Worker…**\ を選択すると、Workerが停止し、スイッチもオフになります。

ローカルのWorkerが動作している間は、同じアカウントのほかのマシンにあるエージェントとターミナルも、このコンピューターを使用できます。このコンピューターのファイルを読み取ったり、ターミナルを開いたり、エージェントを起動したりできます。こうした使用を拒否するには、**Let agents on your other machines use this computer**をオフにしてください。変更はすぐに適用され、このコンピューターのエージェントは動作し続けます。この設定は、ローカルのWorkerをオンにする前にも変更できます。この設定で防げないことについては、「[ほかのWorkerからのコマンドを拒否する](/docs/self-hosting/managing-workers/#refuse-your-other-workers)」を参照してください。

### LeapMuxがSSH鍵のロックを解除しておく時間を選ぶ {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

これらは、**Interactive SSH authentication**に関連する設定です。このコンピューターから[SSHでマシンを追加する](/docs/machines/ssh-hosts/)ときに適用されます。

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Idle timeout** | このデバイス | 4時間 | 指定した時間の間、接続中のどのマシンでも使用されなかった鍵をロックします。15分、1時間、4時間、またはLeapMuxを終了するまでのいずれかを選択できます。 |
| **Maximum key lifetime** | このデバイス | 12時間 | マシンが使用している場合でも、この時間が経過すると鍵をロックします。4時間、8時間、12時間、またはLeapMuxを終了するまでのいずれかを選択できます。 |
| **Lock on sleep or screen lock** | このデバイス | オフ | コンピューターがスリープしたとき、または画面がロックされたときに、すべての鍵をロックします。 |

入力したパスワードにも、同じルールが適用されます。鍵がロックされても、接続中のマシンは接続されたままです。LeapMuxは、次に接続するときに、もう一度入力を求めます。

**Lock Now**は、すべての鍵をすぐにロックします。オペレーティングシステムのパスワードストアに保存したパスワードは削除しません。

LeapMuxがパスフレーズまたはパスワードの入力を求めるダイアログを使うには、OpenSSH 8.5以降が必要です。**Diagnostics**には、LeapMuxが見つけたバージョンが表示されます。

## ファイルとアプリケーション（Files & Applications） {#files--applications}

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Preferred application** | このデバイス | 空 | フォルダーを開くエディターまたはファイルマネージャーを設定します。LeapMux Desktop専用です。 |
| **Reveal after download** | このデバイス | オン | ダウンロードしたファイルを、ファイルマネージャーに表示します。LeapMux Desktop専用です。 |
| **Hidden files in directory picker** | アカウント | オン | フォルダーを選択するときに、ドットで始まるファイルを表示します。 |
| **Confirm before opening untrusted links** | アカウント | オン | 表示テキストがアドレスと一致しないリンクや暗号化されていない`http`リンクを開く前に確認します。`http(s)`以外のスキームは引き続きブロックされます。 |
| **Trusted link domains** | アカウント | 主要な開発者向けドメイン | 一覧にあるドメインへの`https`リンクを確認なしで直接開きます。ワイルドカード（`*.example.com`）はサブドメインだけに一致します。**Reset to Defaults**で初期一覧に戻し、**Clear List**ですべての信頼されていないリンクを確認するようにします。 |

### フォルダーをエディターで開く {#open-a-folder-in-your-editor}

1. タイトルバーの**Open In…**\ をクリックします。
2. アプリケーションを選択します。LeapMuxは、現在のタブのフォルダーをそのアプリケーションで開き、選択した内容を**Preferred application**として記憶します。

それ以降、ボタンにはそのアプリケーションの名前が表示されます。現在のタブのフォルダーを開くには、ボタンをクリックするか、`⇧⌘E` / `Ctrl+Shift+E`を押してください。

- 別のアプリケーションを使用するには、ボタンの横にある矢印をクリックし、アプリケーションを選択してください。
- アプリケーションをインストールした後は、同じメニューの**Refresh App List**をクリックしてください。
- アプリケーションを選択する前にショートカットを押すと、LeapMuxは、最初に見つけたエディターを使用します。
- **Preferred application**フィールドには、`vscode`などのIDを指定します。

タブは、このコンピューターで動作している必要があります。LeapMux Desktopは、別のマシンのフォルダーを開けません。

## 使用量（Usage） {#usage}

これらの設定は、サイドバーの**Usage**セクションと、Usageタブに適用されます。数値については、「[使用量と上限](/docs/agents/usage/)」を参照してください。

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | このデバイス | オン | サイドバーに**Usage**セクションを表示します。 |
| **Quota pace mode** | このデバイス | **Workday (Mon–Fri)** | 上限に対する使用量を、平日だけ、またはすべての曜日で均等に使用した場合のペースと比較します。 |
| **Redact account identifiers** | このデバイス | オフ | Usageのビューとエクスポートで、メールアドレス、組織、フォルダー名を隠します。 |
| **Worker history retention & local CLI scanning** | 1台のマシン | 92日間、読み取りなし | マシンが使用履歴を保持する期間と、どのエージェントの履歴を読み取るかを設定します。 |
| **Model pricing overrides** | オンラインのマシン | なし | モデルの価格を、100万トークンあたりの米ドルで独自に設定するか、別のモデルの価格を使用します。 |

マシンの履歴の設定を変更するには、次の手順に従ってください。

1. マシンを選択します。
2. 日数を入力します。`0`を入力すると、履歴は無期限に保持されます。
3. エージェント自体の履歴をLeapMuxが読み取ることを許可する場合は、そのエージェントを選択します。選択すると、LeapMuxは、LeapMuxの外で行った作業も集計します。
4. **Save Worker**をクリックします。すべてのマシンで同じ値を使用するには、代わりに**Apply to All Online Workers**をクリックします。

オフラインのマシンには、変更が適用されません。LeapMuxは、スキップしたマシンを通知します。

## キーボードショートカット（Keyboard Shortcuts） {#keyboard-shortcuts}

このカテゴリーでは、LeapMuxのコマンドのキーを変更します。デフォルトのキーと変更の手順については、「[キーボードショートカット](/docs/preferences/keyboard-shortcuts/)」を参照してください。

## 詳細設定（Advanced） {#advanced}

| 設定 | 適用範囲 | デフォルト | 機能 |
| --- | --- | --- | --- |
| **Debug logging** | アカウント | オフ | ブラウザーまたはLeapMux Desktopのコンソールに、詳細なメッセージを書き込みます。 |
| **When you log out** | このデバイス | **Ask** | サインアウトするときに、送信していないメッセージや閉じたタブなど、このデバイスにある自分のアカウントのデータを残すか、削除するか、毎回尋ねるかを設定します。 |
| **Trusted Worker keys** | このデバイス | 空 | このデバイスが鍵を信頼しているマシンを、各鍵のSHA-256の値とともに一覧表示します。 |
| **Reset all browser overrides** | このデバイス | なし | このデバイスで上書きした値を削除し、このブラウザーまたはアプリの設定をデフォルトに戻します。 |

**When you log out**は、サインインが必要な環境でだけ表示されます。そのため、SoloモードのLeapMux Desktopには表示されません。この設定は、**Log Out**ダイアログの**Don't ask again**チェックボックスでも変更できます。LeapMuxが削除するものと残るものについては、「[暗号化とデータ](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)」を参照してください。

**Trusted Worker keys**から鍵を削除するのは、鍵が変更された理由がわかっている場合だけにしてください。「[自分のマシン（Worker）](/docs/machines/workers/)」を参照してください。

**Reset Overrides**は、次の値を変更しません。

- アカウントの値
- 信頼済みの鍵
- LeapMux Desktopの**Run local Worker on this device**、**Let agents on your other machines use this computer**、**Interactive SSH authentication**
- LeapMuxがマシンに保存する値

## 管理（Administration） {#administration}

**Administration**の各カテゴリーは、Hub（LeapMuxのサーバー部分）の設定を、Hubを使用する全員に対して変更します。これらのカテゴリーは、管理者だけに表示されます。

- **SoloモードのLeapMux Desktop:** 自分が管理者であり、カテゴリーのロックは常に解除されています。
- **Webブラウザー、または別のマシンのHub:** **Unlock Administration…**\ をクリックし、本人確認をしてください。確認の有効期間が終わると、LeapMuxがカテゴリーを再びロックします。`leapmux up`を使用している場合は、自分が管理者です。

必要なカテゴリーは、目的によって異なります。

- スマートフォンでLeapMuxを開く場合に必要なのは、**Network Access**だけです。「[スマートフォンや別のコンピューターで使う](/docs/machines/phone-and-other-devices/)」を参照してください。
- ほかのすべてのカテゴリーについては、「[設定](/docs/self-hosting/configuration/)」を参照してください。

## スクリプトから設定を変更する {#change-a-setting-from-a-script}

`leapmux settings list`は、アカウントの設定を出力します。`leapmux settings set <key> <value>`は、1つの設定を変更します。これらのコマンドの一覧については、[コマンドリファレンス](/docs/reference/commands/auth-and-session/)を参照してください。このデバイスに適用される設定は、コマンドでは操作できません。
