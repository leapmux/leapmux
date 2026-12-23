---
title: "クイックスタート"
description: "約5分でLeapMuxをインストールし、2つのコーディングエージェントをそれぞれ専用のgit worktreeで並べて実行します。その後、変更をレビューして作業を完了します。"
type: docs
weight: 2
source_blob: ee060b110235651559c14daf158847e0725ef13b
---

約5分で、LeapMuxをインストールし、1つのリポジトリで2つのコーディングエージェントを並べて実行します。その後、変更をレビューして作業を完了します。各エージェントは専用のフォルダーとブランチで作業するため、2つのエージェントが互いのファイルを上書きすることはありません。

## 始める前に {#before-you-begin}

次のものが必要です。

- **対応コンピューター:** Appleシリコン搭載のMac、Windows PC（x64）、またはLinuxコンピューター（x64またはARM64）。
- **ターミナルで動作するコーディングエージェント:** 新しいターミナルウィンドウを開き、`claude --version`や`codex --version`など、使用するエージェントのコマンドを実行してください。エージェントへのサインインもそこで済ませてください。LeapMuxは、そのサインインとサブスクリプションをそのまま使います。Windowsでは、PowerShellで確認してください。LeapMuxは、WSLにだけインストールしたエージェントを見つけられません。「[対応エージェント](/agents/)」を参照してください。
- **Gitリポジトリ:** このコンピューターにあり、1つ以上のコミットを含んでいる必要があります。

## 2つのエージェントを実行する {#run-two-agents}

{{% steps %}}

### LeapMuxをインストールして開く {#install-and-open-leapmux}

使用しているオペレーティングシステムのタブの手順に従ってください。デスクトップアプリの代わりにWebブラウザーを使う場合は、最後のタブの手順に従ってください。

LeapMux Desktopを開くと、スタート画面が表示されます。そこでは、**Solo**を選択したままにしてください。Soloでは、すべてがこのコンピューターで動作し、アカウントは必要ありません。

{{< screenshot src="launcher-view" alt="SoloとDistributedのカードとConnectボタンがあり、Soloが選択されている、LeapMuxの最初の画面" caption="LeapMux Desktopのスタート画面" >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [macOS用のLeapMuxをダウンロード](/download/#macos)し、`.dmg`ファイルを開いて、**LeapMux Desktop**を「アプリケーション」（Applications）フォルダーにドラッグします。Homebrewを使う場合は、代わりに次のコマンドを実行します。

   {{< install-command kind="homebrew-desktop" >}}

2. **LeapMux Desktop**を開きます。初回は、スタート画面に**Full Disk Access required**カードも表示されます。LeapMuxがホームフォルダー内のフォルダーを読み取るには、この権限が必要です。
3. **Open System Settings**をクリックし、一覧で**LeapMux Desktop**をオンにします。その後、LeapMuxは自動的に再起動します。
4. **Connect**をクリックします。
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Windows用のLeapMuxをダウンロード](/download/#windows)し、`.msi`ファイルを実行します。管理者権限は必要ありません。
2. このインストーラーにはコード署名がありません。発行元が不明であるという警告がWindowsに表示された場合は、[ファイルを確認](/docs/getting-started/installation/#install-leapmux-desktop)できます。その後、「詳細情報」（More info）と「実行」（Run anyway）をクリックします。
3. スタートメニューから**LeapMux Desktop**を開き、**Connect**をクリックします。
{{< /tab >}}

{{< tab name="Linux" >}}
1. DebianまたはUbuntuでは、[`.deb`パッケージをダウンロード](/download/#linux)します。ほかのディストリビューションでは、[AppImage](/docs/getting-started/installation/#install-leapmux-desktop)を使います。
2. ダウンロード先のフォルダーで、パッケージをインストールします。

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. デスクトップのメニューから**LeapMux Desktop**を開き、**Connect**をクリックします。
{{< /tab >}}

{{< tab name="Webブラウザー" >}}
1. macOSまたはLinuxでは、`leapmux`コマンドをインストールします。Windowsでは、[アーカイブファイル](/download/#install-from-an-archive)を使います。

   {{< install-command kind="install-script" >}}

2. LeapMuxを起動します。

   ```sh
   leapmux up
   ```

   ターミナルで`leapmux`が見つからない場合は、`~/.local/bin/leapmux up`を実行します。

3. LeapMuxを自動的に起動するタイミングを尋ねられます。Enterキーを押して、デフォルトの選択肢をそのまま選びます。通常はログイン時の自動起動、デスクトップのないLinuxサーバーではシステム起動時の自動起動です。
4. `Apply this configuration? [y/N]`と表示されたら、`y`を入力します。Enterキーだけを押すと、LeapMuxは起動しません。Windowsでは、Windowsアカウントのパスワードも求められます。
5. `Solo started.`と表示されたら、ブラウザーで`http://127.0.0.1:4327`を開きます。
6. `solo`アカウントの新しいパスワードを2回入力し、**Set Password**をクリックします。

サーバーでは、手順4で`sudo`がパスワードを求めることがあります。手順5の前に、手元のコンピューターで`ssh -L 4327:127.0.0.1:4327 <user>@<server>`を実行し、そのターミナルを開いたままにしてください。その後、手元のブラウザーで上記のアドレスを開いてください。
{{< /tab >}}
{{< /tabs >}}

**Start a Workspace**という見出しと、その下にフォームが表示されます。ドキュメントでは、このフォームをlauncherと呼びます。

### 1つ目のエージェントを起動する {#start-the-first-agent}

フォームでは、**Agent**を選択したままにしてください。メッセージ入力欄の上の行は、エージェントが作業する場所を示します。下の行は、使用するエージェントを示します。

{{< screenshot src="quick-start-launcher" alt="「Start a Workspace」という見出しのフォーム。リポジトリpayments-apiが選択され、ブランチボタンにCreate New Worktreeと表示され、ブランチ名がexploreになり、メッセージ入力欄にエージェントへのメッセージが入力された状態" caption="**Send**をクリックする前のフォーム" >}}

1. メッセージ入力欄の上にあるフォルダーボタンをクリックします。このボタンには、ホームフォルダーの名前が表示されています。
2. ホームフォルダーをクリックして開き、自分のリポジトリまで進みます。一覧の上の入力欄にパスを入力することもできます。その後、**Use Folder**をクリックします。`main · Use Current State`のようなブランチボタンが表示されます。
3. ブランチボタンをクリックし、**Create New Worktree**を選択します。
4. **Branch name**で、提案された名前を`explore`に置き換えます。
5. メッセージ入力欄の下に表示されるエージェントを確認します。別のエージェントまたはモデルを使うには、その名前をクリックします。
6. 次のメッセージを入力し、**Send**をクリックします。

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

チャットが開き、エージェントがファイルを読み始めます。左サイドバーには、タブが入った新しいworkspaceが表示されます。`Agent Gabe`のようなエージェントの名前と、workspaceの名前は、LeapMuxが決めます。

worktreeは、同じリポジトリの2つ目のフォルダーで、専用のブランチを使います。LeapMuxは、リポジトリと同じ親フォルダー内の`<repository>-worktrees/explore`にworktreeを作成します。

次の2つが表示され、応答を求められることがあります。

- **メッセージ入力欄の上の承認リクエスト:** エージェントは、コマンドの実行やファイルの変更の前に、確認を求めることがあります。**Allow**または**Deny**をクリックしてください。「[権限と承認](/docs/agents/permissions/)」を参照してください。
- **LeapMux Desktopの上部のバー:** LeapMuxの外で使うツールのセットアップを案内します。**Not Now**をクリックしてください。[後でセットアップ](/docs/cli/developer-tools/)できます。

### 2つ目のエージェントを起動する {#start-the-second-agent}

1. チャットの上のタブバーで、**New Agent**（星のアイコン）をクリックします。同じリポジトリが選択された状態で、フォームがもう一度開きます。
2. ブランチボタンをクリックし、**Create New Worktree**を選択します。
3. **Branch name**で、提案された名前を`readme-fix`に置き換えます。
4. 次のメッセージを入力し、**Send**をクリックします。

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

タブバーに2つのタブが並びます。2つのエージェントは同時に作業します。

### 両方のエージェントを並べて表示する {#show-both-agents-side-by-side}

1. タブバーの右端で、**Split Vertically**（2つの列のアイコン）をクリックします。右側に、新しい空のtileが開きます。tileは、ウィンドウの中の1つの領域で、独自のタブバーがあります。
2. 2つ目のエージェントのタブを、新しいtileのタブバーにドラッグします。

{{< screenshot src="quick-start-split" alt="2つのtileがあるLeapMuxのウィンドウ。左では1つ目のエージェントがリポジトリを説明し、右では2つ目のエージェントがREADMEファイルの変更を示している画面" caption="1つのリポジトリで作業する2つのエージェント。それぞれに専用のtile、フォルダー、ブランチがあります。" >}}

ウィンドウの一番下のメッセージ入力欄は、最後にクリックしたチャットのものです。ドキュメントでは、このメッセージ入力欄をcomposerと呼びます。

### 変更をレビューする {#review-the-change}

1. 2つ目のエージェントの回答の下に「Turn ended」という行が表示されるまで待ち、そのチャットをクリックします。
2. 右サイドバーの**Files**で、**Changed**を選択します。このworktreeの最後のコミットと異なるファイルの一覧が表示されます。
3. READMEファイルをクリックします。新しいタブが開いてチャットが隠れ、変更前と変更後のテキストが表示されます。

修正を頼む場合は、エージェントのタブをクリックしてチャットに戻り、メッセージを送信します。[差分の行をコメント付きで送る](/docs/guides/review-a-change/)こともできます。

### 作業を完了する {#finish-the-work}

1. 2つ目のエージェントのタブに戻り、次のメッセージを送信します。

   ```text
   Commit your change with a clear message.
   ```

2. もう一度「Turn ended」と表示されたら、READMEファイルのタブを閉じ、次にエージェントのタブを閉じます。このworktreeを使うタブがほかにないため、**Close Last Tab**ダイアログが開きます。
3. ダイアログに**Push**が表示された場合は、クリックしてブランチを`origin`にプッシュします。ダイアログは開いたままになります。
4. 次のどちらかのボタンをクリックし、もう一度クリックして確定します。
   - **Close Anyway**は、フォルダーとブランチをディスクに残します。
   - **Delete Worktree**は、フォルダーとブランチを削除します。ブランチをプッシュもマージもしていない場合、そのコミットは失われます。
5. 1つ目のエージェントのタブを閉じます。このエージェントは何も変更していないため、**Delete Worktree**をクリックして確定します。

LeapMuxには、プルリクエスト用のボタンはありません。タブを閉じる前に、エージェントにプルリクエストの作成を依頼してください。

### エージェントを動かし続ける {#keep-the-agents-running}

エージェントが作業するのは、LeapMuxが動作していて、コンピューターがスリープしていない間だけです。

- **LeapMux Desktopの場合:** ウィンドウを閉じるとLeapMuxは終了し、エージェントは停止します。エージェントを動かし続けるには、左上の**Menu**ボタンをクリックし、**Preferences → Desktop**を開いてください。macOSでは**Menu bar icon**、WindowsとLinuxでは**Tray icon**をオンにしてください。
- **Webブラウザーの場合:** ブラウザーを閉じても、エージェントは動作を続けます。ログイン時にLeapMuxを起動することを選択した場合、コンピューターからログアウトするとLeapMuxは停止します。

LeapMuxをもう一度起動すると、タブと会話が復元されます。そのほかの場合も含めた一覧については、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

{{% /steps %}}

## 問題が起きた場合 {#if-something-goes-wrong}

- **エージェントが見つからない、または「No agents available」と表示される:** 新しいターミナルウィンドウで、エージェントのコマンドが動作することを確認してください。その後、メッセージ入力欄の下にあるエージェントのメニューを開き、一覧の上部にある更新ボタンをクリックしてください。そのほかの確認方法については、「[エージェントとターミナルの問題を解決する](/docs/troubleshooting/agents-and-terminals/)」を参照してください。
- **ブランチボタンが表示されない:** 選択したフォルダーが、Gitリポジトリの最上位のフォルダーではありません。`.git`があるフォルダーを選択してください。
- **MacでConnectをクリックできない:** LeapMuxにフルディスクアクセスがまだ許可されていません。macOSのタブの手順3をもう一度実行してください。
- **エージェントがプロジェクトをビルドまたはテストできない:** 新しいworktreeには、最後のコミットのファイルだけが入っているため、`node_modules`フォルダーと`.env`ファイルがありません。これらを用意するようにエージェントに依頼するメッセージの例については、「[新しいworktreeを準備する](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree)」を参照してください。

## 次のステップ {#next-steps}

- [エージェントを並列で実行する](/docs/guides/parallel-agents/): 1つの大きなタスクを、複数のエージェントに分担させます。
- [変更をレビューしてコメントを送る](/docs/guides/review-a-change/): 差分の行を引用してエージェントに送り、結果をプッシュします。
- [LeapMuxの仕組み](/docs/getting-started/how-it-works/): ドキュメントのほかのページで使う、いくつかの用語を確認します。
- [構成を選ぶ](/docs/getting-started/choose-a-setup/): 別のマシンやスマートフォンを追加したり、チームで使ったりするための構成を選びます。
