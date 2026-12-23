---
title: "Workspaceを管理する"
description: "workspaceを作成する、対応が必要なタブを見つける、リポジトリをピン留めする、古い作業をアーカイブまたは削除する、1つのworkspaceを複数のデバイスで使う方法を説明します。"
type: docs
weight: 1
source_blob: 8d789a90ea428a14855089d5b122dea2c3912cd6
---

**workspace**は、機能の開発やバグの修正など、1つの作業で使うタブをまとめたものです。このページでは、workspaceを作成する方法、その中でタブを見つける方法、古い作業を片付ける方法を説明します。

一度に表示できるworkspaceは1つです。ほかのworkspaceのエージェントとターミナルは、動作し続けます。workspaceは自分のアカウントに属し、ほかの人とは共有できません。

## Workspaceを作成する {#create-a-workspace}

1. 左サイドバーで、**Workspaces**の横にある\ **`⋯`**\ メニューを開きます。
2. **New Workspace…**\ を選択するか、`⌥⌘N` / `Ctrl+Alt+N`を押します。
3. 提案されたタイトルをそのまま使うか、自分で入力します。[Hub](/docs/getting-started/how-it-works/)はタイトルを読み取れるため、シークレットや非公開のパスを含めないでください。
4. **Create**をクリックします。

新しいworkspaceが開き、launcherが表示されます。launcherは、[最初のタブを開く](/docs/workspace/open-a-tab/)ためのフォームです。

{{< screenshot src="workspace-section-menu" alt="Workspacesセクションのメニュー。New Workspace、New Workspace Inの下の4つのリポジトリ、Filter Workspaces、Sort By、Collapse All、Expand All、Locate Active Tabがある画面" caption="Workspacesの横にあるメニューです。" >}}

より手早い方法が2つあります。

- **launcherから作成する:** 開いているworkspaceがない場合、LeapMuxは**Start a Workspace**という見出しの下にlauncherを表示します。そこでタブを開いてください。LeapMuxがworkspaceを作成し、ランダムな3つの単語をタイトルとして付けます。
- **リポジトリを指定して作成する:** 同じメニューの**New Workspace In**の下でリポジトリを選択し、**Create**をクリックしてください。launcherは、そのフォルダーと、そこで最後に使った[Gitモード](/docs/workspace/worktrees-and-branches/#the-five-git-modes)が選択された状態で開きます。メニューには、開いているタブが使っているリポジトリが最大8つ表示されます。

## サイドバーで目的の項目を見つける {#find-your-way-in-the-sidebar}

サイドバーは、各workspaceの下に、タブを場所ごとにまとめて表示します。

- **checkout**は、リポジトリの1つの作業コピーです。行には、`payments-api · main`のように、リポジトリとブランチが表示されます。
- Gitを使っていない**フォルダー**には、パスが表示されます。
- **Viewers**には、画像など、どのフォルダーにも属さないタブが入ります。

{{< screenshot src="sidebar-workspaces" alt="左サイドバー。3つのworkspaceがあり、そのうち1つが開いて3つのcheckoutとそのタブが表示され、その下にArchivedセクション、2つのWorker、Usageセクションがある画面" caption="各workspaceのタブは、使っているリポジトリとブランチの下に一覧表示されます。" >}}

チェックマークは、表示中のタブを示します。workspaceの行の末尾にある数字は、開いているタブの数です。

| 目的 | 操作 |
| --- | --- |
| Workspaceに移動する | タイトルをクリックします。 |
| 任意のworkspaceのタブに移動する | タブをクリックします。 |
| 現在のタブをサイドバーに表示する | **Workspaces**の横にある十字線のアイコンをクリックします。 |
| タブバーの別のタブをサイドバーに表示する | タブを右クリックし、**Locate in Sidebar**を選択します。 |
| Workspaceの名前を変更する | タイトルをダブルクリックします。 |
| 行のメニューを開く | **`⋯`**\ をクリックするか、行を右クリックします。 |
| 今は必要のないworkspaceを隠す | **Workspaces**のメニューで**Filter Workspaces**を選択し、タイトルの一部を入力します。 |
| 順序を変更する | **Workspaces**のメニューで**Sort By**を選択します。 |

workspaceを自分で決めた順序に並べるには、**Sort By → Manual**のままにして、行をドラッグしてください。フィルターまたはほかの並べ替え順が有効な間は、行を別の位置にドラッグできません。

## 対応が必要なタブを確認する {#see-which-tabs-need-you}

LeapMuxは、**Workspaces**の見出しの下に、更新の一覧を表示します。対象は、アーカイブしていないすべてのworkspaceです。最も緊急の項目から順に表示されます。

1. 許可、回答、または計画の承認を待っているエージェント
2. エラーと、終了したターミナル
3. 完了したターンと、ターミナルの新しい動き。ターンは、ユーザーのメッセージから最後の返信までの、エージェントの作業です。

項目をクリックすると、そのタブに移動します。`⇧⌘A` / `Ctrl+Shift+A`を押すと、次の項目のタブに移動します。一覧に表示される項目は2つです。残りを見るには、**Show N More**をクリックしてください。

リクエストは、ユーザーが応答するか、エージェントが取り消すまで一覧に残ります。ほかの項目を削除するには、\ **×**\ をクリックしてください。一覧の項目が2つを超えると、**Clear Done**で3番目のグループの項目をすべて削除できます。

画面に表示されているタブのエラーや更新は、一覧に表示されません。[子タブ](/docs/workspace/open-a-tab/#open-a-child-tab)の完了したターンも表示されません。

一覧の表示と非表示を切り替えるには、**Workspaces**の横にあるベルをクリックしてください。一覧が空になると、ベルは消えます。ベルに斜線が付いている場合、ターン終了の通知音はオフになっています。

## リポジトリやフォルダーをピン留めする {#pin-a-repository-or-a-folder}

サイドバーにcheckoutが表示されるのは、タブがそのcheckoutを使っている間だけです。最後のタブを閉じた後も行を残すには、checkoutをピン留めします。

1. サイドバーで、checkoutまたはフォルダーの\ **`⋯`**\ メニューを開きます。
2. **Pin Checkout**または**Pin Folder**を選択します。行にピンが表示されます。

{{< screenshot src="checkout-pins" alt="ピン留めしたcheckoutのサイドバーのメニュー。New Tab Here、Inspect Changes、Unpinと、ブランチとworktreeのコマンドがある画面" caption="ピン留めしたcheckoutのメニューです。" >}}

ピン留めしたcheckoutのメニューには、次のコマンドがあります。

- **New Tab Here**は、この場所を選択した状態でlauncherを開きます。このコマンドは、すべての行にあります。
- **Inspect Changes**は、checkoutの変更されたファイルを**Files**セクションに表示します。タブを開いていなくても使えます。
- **Unpin**は、ピン留めを解除します。ファイルは変更されず、タブも閉じません。

ピン留めしたcheckoutは、ブランチを切り替えてもピン留めされたままです。ピン留めによって、エージェントにフォルダーへのアクセス権が与えられることはありません。

リポジトリ用のworkspaceを作成するときに、リポジトリをピン留めすることもできます。ダイアログで**Pin this checkout**を選択してください。

{{< screenshot src="new-workspace-dialog" alt="「Rate limit middleware」というタイトル、リポジトリのパス、Pin this checkoutのチェックボックスがある、New Workspaceダイアログ" caption="メニューでリポジトリを選択した場合にのみ、パスとピン留めの項目がダイアログに表示されます。" >}}

## Workspaceをアーカイブまたは削除する {#archive-or-delete-a-workspace}

会話履歴を残しておきたい場合は、workspaceをアーカイブしてください。必要がなければ、削除してください。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 動作中のエージェントとターミナル | 停止する | 停止する |
| タブ、会話履歴、レイアウト | 読み取り専用で残る | 失われる |
| ファイル、ブランチ、worktree | ディスクに残る | ディスクに残る |
| 元に戻す方法 | **Unarchive** | なし |

{{< callout type="warning" >}}
workspaceの削除は元に戻せません。
{{< /callout >}}

1. workspaceの\ **`⋯`**\ メニューを開きます。
2. **Archive**または**Delete**を選択します。
3. ダイアログで確定します。

workspaceを**Archived**セクションにドラッグすることもできます。その場合も、同じダイアログが開きます。

その時点でマシンがオフラインの場合、そのマシンのエージェントとターミナルは、マシンが再び接続したときに停止します。

アーカイブしたworkspaceは、**Archived**セクションに移動します。会話履歴は読めますが、メッセージを送信したり、タブを開いたり、ブランチを変更したりすることはできません。

作業を続けるには、workspaceのメニューで**Unarchive**を選択してください。LeapMuxは、エージェントをもう一度起動し、キューを再開します。アーカイブによって停止したターンは再開されないため、エージェントに作業を続けるように伝えてください。ターミナルで新しいシェルを起動するには、そのターミナルで`Enter`を押してください。

**Archived**の横にある\ **`⋯`**\ メニューには、さらに2つのコマンドがあります。**Unarchive All**は、アーカイブしたすべてのworkspaceを元に戻します。**Empty Archive…**\ は、アーカイブしたすべてのworkspaceを削除します。

workspaceを削除しても、そのworktreeはディスクに残ります。worktreeを削除するには、「[古いworktreeを整理する](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)」を参照してください。エージェントが停止するそのほかのケースについては、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

## 1つのworkspaceを複数のデバイスで使う {#use-a-workspace-on-several-devices}

自分のアカウントで同じHubにサインインしているすべてのブラウザーとすべてのLeapMux Desktopに、同じworkspaceが表示されます。1台のデバイスで行った変更は、すぐにほかのデバイスにも表示されます。2台のデバイスが同じ項目を同時に変更した場合は、後の変更が残ります。

| すべてのデバイスで共通 | デバイスごとに別々 |
| --- | --- |
| Workspaceと、そのタイトル、順序、ピン留め | 表示中のworkspace、tile、タブ |
| タブとそのタイトル | 入力したが送信していないテキスト |
| Tile、そのサイズ、フローティングウィンドウ | [下書き](/docs/workspace/open-a-tab/#drafts)と、閉じたタブの一覧 |
| エージェント、ターミナル、その出力 | サイドバーの並べ替え順、フィルター、折りたたんだグループ |

自分のコンピューターのworkspaceをスマートフォンや別のコンピューターで開くには、「[スマートフォンや別のコンピューターで使う](/docs/machines/phone-and-other-devices/)」を参照してください。

LeapMuxがターン終了の通知音を鳴らすのは、最後に使ったウィンドウだけです。どのworkspaceを表示しているかに関係なく、ブラウザーの各タブとLeapMux Desktopの各ウィンドウを、それぞれ1つのウィンドウとして数えます。1台のデバイスで音を鳴らさないようにするには、そのデバイスで次の手順を行います。

1. **Preferences → Notifications**を開きます。
2. **Turn-end sound**の横にある**Account default**をクリックし、**Override on This Device**を選択します。この手順を省くと、次の選択がすべてのデバイスに適用されます。
3. **None**を選択します。

## 問題が起きた場合 {#if-something-goes-wrong}

### 新しいworkspaceの作成をLeapMuxが確認できなかった {#leapmux-did-not-confirm-the-new-workspace}

LeapMuxがworkspaceを作成している間に、Hubへの接続が失敗することがあります。ダイアログにエラーが表示されていても、workspaceが作成されている可能性があります。**Retry Same Creation**をクリックしてください。LeapMuxは同じリクエストをもう一度送信するため、2つ目のworkspaceが作成されることはありません。

workspaceがレイアウトなしで開いた場合は、**Retry Load**をクリックしてください。

### ピン留めした場所に警告が表示される {#a-pinned-location-shows-a-warning}

行にポインターを合わせると、保存されたパスと理由が表示されます。確認してから、行のメニューを使ってください。

| ラベル | 意味 | 対処 |
| --- | --- | --- |
| **Missing** | 保存されたパスにフォルダーがありません。 | フォルダーを元の場所に戻し、**Retry**を選択します。 |
| **Inaccessible** | LeapMuxがフォルダーを読み取れません。 | アクセス権を修正し、**Retry**を選択します。 |
| **Replaced** | パスに、別のフォルダーまたはリポジトリがあります。 | そこでタブを開き、新しい行をピン留めし、古い行のピン留めを解除します。 |

マシンがオフラインの間も、行のピン留めを解除できます。workspaceに**Retry Pin Change**ボタンが表示された場合、直前のピン留めまたはその解除をHubが確認できていません。もう一度送信するには、そのボタンをクリックしてください。

### 2台目のデバイスに変更が表示されない {#a-second-device-does-not-show-a-change}

1. 両方のデバイスが、同じHubと同じアカウントを使っていることを確認します。
2. 両方のデバイスが、同じworkspaceを表示していることを確認します。
3. 古い状態を表示しているデバイスで、ページを再読み込みするか、LeapMux Desktopを再起動します。

## 関連ページ {#related}

- [タブ](/docs/workspace/tabs/): workspaceのタブを閉じたり、もう一度開いたり、移動したりします。
- [Worktreeとブランチ](/docs/workspace/worktrees-and-branches/): リポジトリのコピーをエージェントごとに用意します。
- [Workspaceとタブのコマンド](/docs/reference/commands/workspaces-and-tabs/): スクリプトからworkspaceを作成、アーカイブ、エクスポートします。
