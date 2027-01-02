---
title: "対応が必要なタブ"
description: "各ワークスペースで応答を待つエージェントを探し、サイドバーで承認リクエストに応答します。変更のレビュー方法と、1台のデバイスだけでターン終了時の音をオフにする方法も説明します。"
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

左サイドバーの**Workspaces**の下に、応答を待っているエージェントが表示されます。今読んでいるチャットを開いたまま、ここでコマンドの実行を許可できます。

{{< screenshot src="attention-list" alt="Workspacesの下にある一覧。RefundsのCheck retriesがgo test ./...の実行許可を求め、TelemetryのTrace retentionが回答を待っている画面" caption="コマンドの実行を許可するにはAllowを、拒否するにはDenyをクリックしてください。チャットで質問に答えるには、Trace retentionをクリックしてください。" >}}

## 一覧の見方 {#read-the-list}

一覧のタブをクリックすると、そのタブが開きます。`⌘J` / `Ctrl+J`を押すと、一覧の次のタブに移動します。WindowsまたはLinuxでターミナルにフォーカスがあるときは、`Ctrl+Shift+J`を押してください。このショートカットは、共有メモリに関する質問など、タブのない項目を飛ばします。

**Workspaces**の横のベルに、項目数が表示されます。ベルをクリックすると、一覧の表示と非表示を切り替えられます。一覧が空になると、ベルは消えます。

一覧の対象は、アーカイブしていないすべてのワークスペースです。最初に表示される項目は最大4つです。残りを見るには、**Show N More**をクリックしてください。

| 表示順 | 表示される項目 |
| --- | --- |
| 1 | 許可、回答、または計画の承認を待っているエージェント |
| 2 | [共有メモリに関する質問](#review-changes-to-memory-roles-and-launch-defaults)、[オートメーションの通知](/docs/automations/runs/#notifications-and-attention)、エージェントによる変更のレビューカード |
| 3 | エラーと終了したターミナル |
| 4 | 完了したターン、**Tell Me**に設定したオートメーションの実行完了、ターミナルの新しい出力 |

ユーザーがメッセージを送ってからエージェントが最後の返信を送るまでが1ターンです。画面に表示されているタブのエラーや更新は、一覧に表示されません。ユーザーの応答が必要なリクエストは表示されます。

通常、[ミュート中のタブや親タブに委任中のタブ](/docs/workspace/tabs/#tab-notifications)は一覧に表示されません。ただし、次の2つの場合は、ユーザーの応答が必要になることがあります。

- 親タブに委任中の子タブが許可や回答を待っていて、親タブが停止するか、アイドル状態が続く場合です。
- [オートメーションの実行](/docs/automations/runs/#notifications-and-attention)がユーザーの回答を待っている場合です。そのタブをミュートしていても、回答が必要です。

## Overviewを開く {#open-overview}

`⇧⌘O` / `Ctrl+Shift+O`を押すか、コマンドパレットで**Toggle Overview**を選択するか、ワークスペースセクションのメニューで**Overview**を選択してください。**Current Workspace**または**All Workspaces**を選ぶと、表示対象を切り替えられます。

**Open in Tab**をクリックすると、Overviewを作業中の画面と並べて表示しておけます。選択した表示対象と集計期間はタブに引き継がれます。

Overviewでは、対応が必要な項目、作業中のエージェント、最近のアクティビティの集計をまとめて確認できます。**Since you were away (digest)**\ で、**Last Visit**、**1h**、**24h**、**7d**のいずれかを選んでください。集計には、オンラインのWorkerで完了したターン、To-do、オートメーションの実行、記録済みの使用量が含まれます。

{{< screenshot src="workspace-overview" alt="Needs attention、Active & working、Since you were away (digest)の各セクションを表示するOverview" >}}

コマンドラインでは、現在の状態を確認するには`leapmux tree`を、最近のアクティビティを確認するには`leapmux digest --since 24h`を実行してください。

## エージェントに応答する {#answer-an-agent}

許可するかどうかを決める前に、タブのタイトルの下にあるコマンドまたはファイル名を確認してください。

- **Allow**をクリックすると操作を許可し、**Deny**をクリックすると拒否します。**Deny & Stop**をクリックすると、操作を拒否してターンも終了します。
- **Allow**の横の矢印をクリックすると、操作の許可と同時に権限モードを変更するメニューが開きます。変更後のモードはセッションの終了まで適用されます。
- ファイルを変更する場合や、サイドバーにリクエスト全体を表示できない場合は、**Allow**の代わりに**Review…**\ が表示されます。ダイアログで内容を確認してから、許可するかどうかを決めてください。LeapMuxが引数の一部を取得できなかった場合は、**Open Chat**をクリックしてください。

質問や計画の場合は、タブのタイトルをクリックしてチャットで応答してください。各承認の適用範囲については、「[サイドバーから応答する](/docs/agents/permissions/#answer-from-the-sidebar)」を参照してください。

## 共有メモリ、ロール、起動時のデフォルトの変更をレビューする {#review-changes-to-memory-roles-and-launch-defaults}

レビューカードに表示される変更は、すでに適用されています。レビュー中もエージェントは作業を続けられます。

エージェントがロール、指示、共有メモリの設定、または[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)を変更すると、共有メモリがオフでもカードが表示されます。[共有メモリのエントリーに対する影響の大きい変更](/docs/workspace/shared-memory/#review-what-agents-change)や[オートメーションの変更](/docs/automations/runs/#when-an-agent-changes-an-automation)でも、カードが表示されます。

**Review…**\ をクリックすると、現在の状態とバージョン1を比較したり、以前のバージョンを確認したりできます。変更によって**Bypass**または確認なしで動作するエージェントが選択された場合は、カードとダイアログに黄色の警告が表示されます。

{{< screenshot src="launch-defaults-approval-dialog" alt="Bypassの黄色の警告、現在のデフォルト、以前のバージョンごとのRestoreボタンを示すChanged Launch Defaultsダイアログ" caption="以前のバージョンを復元するかどうかを決める前に、現在の権限を確認してください。" >}}

レビューカードを閉じたりスヌーズしたりできるのは、ユーザーだけです。**Deleted Automation**のカードはスヌーズできません。オートメーションのレビューカードを閉じると、その変更について保存されていた以前のバージョンも削除されます。

- 変更をそのまま残すには、カードの\ **×**\ またはダイアログの**Dismiss**をクリックしてください。
- 変更を元に戻すには、**Restore**をクリックしてください。以前のバージョンが複数ある場合は、**Restore…**\ をクリックして1つ選んでください。削除したロールを復元すると、ロールと一緒に削除されたエントリーも復元されます。
- 新しいエントリーやロールを削除するには、**Delete**をクリックしてください。新しいロールにすでにエントリーがある場合や、作成後にさらに編集された場合は、先にレビューダイアログが開きます。

共有メモリがオンの場合、次の2つの質問には、LeapMuxが変更を加える前に回答する必要があります。

- エージェントが確認済みのエントリーを`AGENTS.md`または`CLAUDE.md`に追加するタスクを始めた場合、その内容がデフォルトブランチに反映されると、LeapMuxが共有メモリのエントリーをどうするか確認します。エントリーを残すには**Keep**を、削除するには**Delete**を選択してください。ファイルの内容は変わりません。
- Gitのチェックアウトが別のリモートリポジトリを指すようになると、共有メモリを引き継ぐかどうかを尋ねられます。空の状態から始めるには、**Start Empty**を選択してください。引き継ぐ場合は、先に**Review…**\ をクリックしてリポジトリを比較してください。

## 項目を隠す・削除する {#hide-or-remove-an-item}

目覚まし時計のアイコンをクリックすると、リクエストが30分間非表示になります。時間を変更するには、時計の横の矢印をクリックし、**2 Hours**または**Until Tomorrow at 9:00**を選択してください。

{{< screenshot src="attention-snooze" alt="30 Minutes、2 Hours、Until Tomorrow at 9:00の選択肢が並ぶ、Trace retentionの目覚まし時計のメニュー" caption="スヌーズするとリクエストは非表示になりますが、エージェントは引き続き応答を待ちます。" >}}

タブに新しい動きがあったり、エージェントが同じ項目を再び編集したりすると、スヌーズした項目が予定より早く一覧に戻ることがあります。

- 更新の通知を閉じるには、**×**\ をクリックしてください。リクエストは、誰かが応答するか、エージェントが取り消すまで一覧に残ります。
- 完了したターンとターミナルの新しい出力を一覧から削除するには、**Clear Done**をクリックしてください。スヌーズした項目は後で一覧に戻ります。

**Clear Done**は、一覧の項目が4つを超え、完了したターンまたはターミナルの新しい出力が1つ以上ある場合に表示されます。一覧を折りたたんだときにほかの種類の項目が隠れている場合は、先に**Show N More**をクリックしてください。

## まだレビューしていない変更を確認する {#see-what-you-did-not-review}

[閲覧済みにしていない](/docs/guides/review-a-change/)変更があるワークスペースが3つ以上になると、**Workspaces**セクションに、まだレビューしていない行の数を示す通知が表示されます。通知をクリックしてワークスペースを選択すると、そのワークスペースで変更されたファイルの一覧が開きます。[ピン留めしたワークスペース](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)は対象外です。

## ターンの終了を音で知る {#hear-when-a-turn-ends}

LeapMuxでは、エージェントがターンを終えたとき、回答待ちになったとき、または終了したときに音を鳴らせます。音が鳴るのは、最後に使ったブラウザーのタブまたはデスクトップアプリのウィンドウだけで、1分に最大1回です。

ミュート中のタブでは音は鳴りません。親タブに委任中のタブでは、承認リクエストや質問にユーザーの応答が必要な場合にだけ鳴ります。音が鳴らないほかの条件については、「[通知（Notifications）](/docs/preferences/settings/#notifications)」を参照してください。

**Workspaces**の横のベルに斜線が付いている場合、音はオフになっています。1台のデバイスだけで音をオフにするには、そのデバイスで設定を変更してください。

1. **Preferences → Notifications**を開きます。
2. **Turn-end sound**の横にある**Account default**をクリックし、**Override on This Device**を選択します。この手順を省くと、アカウント全体の音の設定が変わります。
3. **None**を選択します。

{{< screenshot src="attention-sound" alt="Turn-end soundの横にあるAccount defaultメニュー。Use Account DefaultとOverride on This Deviceを表示した画面" caption="Noneを選ぶ前に、Override on This Deviceを選択してください。" >}}

## コマンドラインを使う {#use-the-command-line}

次のコマンドで、対応が必要なタブを一覧表示できます。ミュート中のタブや親タブに委任中のタブも含まれますが、スヌーズ中のタブは表示されません。各タブの通知モードを確認するには、`--json`を付けてください。

```sh
leapmux tab list --attention
```

`<tab>`はタブIDに置き換えてください。1つ目のコマンドはタブを2時間スヌーズします。2つ目のコマンドは更新の通知を閉じます。応答が必要なリクエストは閉じられません。

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

共有メモリ、ロール、起動時のデフォルトに関する質問やレビューカードには、次の[コマンド](/docs/reference/commands/memory/)を使ってください。オートメーションのカードには[専用のコマンド](/docs/reference/commands/automations/)があります。

| 作業 | コマンド |
| --- | --- |
| レビューカードを一覧表示する | `leapmux memory notices` |
| カードを閉じる、または変更を元に戻す | `leapmux memory dismiss <notice>`または`leapmux memory revert <notice>` |
| 削除したロールとそのエントリーを復元する | `leapmux role restore <role>` |
| 質問を一覧表示する | `leapmux memory requests` |
| 質問に答える | `leapmux memory approve <change>`または`leapmux memory deny <change>` |
| カードまたは質問をスヌーズする | `leapmux memory snooze <id>` |

## 関連ページ {#related}

- [権限と承認](/docs/agents/permissions/): エージェントが確認を求める頻度を決めます。
- [ワークスペースを管理する](/docs/workspace/workspaces/): サイドバーでタブを見つけたり、ワークスペースをリポジトリ別にまとめたりします。
- [キーボードショートカット](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): コマンドパレットで、承認リクエスト、タブ、ファイルを見つけます。
