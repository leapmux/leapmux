---
title: "Worktreeとブランチ"
description: "エージェントごとに専用のGit worktreeを用意して作業の準備を整える方法、ブランチを切り替えたり作成したりする方法、作業結果をコミットしてプッシュする方法を説明します。"
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

2つのエージェントが同じフォルダーで作業すると、互いのファイルを上書きしてしまいます。このページでは、エージェントごとに専用のGit worktreeを用意する方法、ブランチを変更する方法、作業結果をプッシュする方法を説明します。作業が終わったら、「[Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/)」を参照してください。

**worktree**は、リポジトリのファイル一式のコピーを独自に持つ、2つ目のフォルダーです。ブランチも専用のものを使います。リポジトリのすべてのworktreeは1つの履歴を共有するため、ブランチは通常どおりマージできます。クローンしたフォルダーを、**メインのチェックアウト**と呼びます。

## エージェントに専用のworktreeを用意する {#give-an-agent-its-own-worktree}

コミットが1つ以上あるGitリポジトリが必要です。

1. [タブバー](/docs/workspace/open-a-tab/)の**New Agent**をクリックします。ランチャー（新しいタブを開くためのフォーム）が開きます。
2. リポジトリの最上位フォルダーを選択します。ランチャーには、最初に[現在のタブのフォルダー](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)が設定されています。サブフォルダーを選択した場合、Gitボタンは表示されません。
3. ブランチと**Use Current State**が表示されたボタンをクリックし、**Create New Worktree**を選択します。
4. 提案された**Branch name**をそのまま使うか、自分で入力します。新しいブランチは、**Base branch**の最後のコミットから始まります。
5. メッセージを書き、エージェントを起動します。

左サイドバーに、リポジトリと新しいブランチを示す新しい行が表示されます。エージェントのタブは、その下にあります。

{{< screenshot src="launcher-git-options" alt="エージェント用のランチャー。mainとUse Current Stateが表示されたGitボタンのメニューが開き、5つのGitモードが並ぶ画面" caption="ランチャーのGitボタンには、ブランチとGitモードが表示されます。" >}}

{{< callout type="warning" >}}
ランチャーは、最初に**Use Current State**が選択された状態で開きます。このモードはworktreeを作成しません。このモードのまま同じフォルダーで起動した2つのエージェントは、ファイル、ブランチ、ステージ済みの変更を共有します。worktreeにあるエージェントのタブから2つ目のエージェントを起動した場合も同じです。
{{< /callout >}}

LeapMuxは、リポジトリと同じ階層にある、名前の末尾が`-worktrees`のフォルダーにworktreeを作成します。

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

worktreeはファイルを分離しますが、エージェントがマシンでできることは制限しません。制限する方法については、「[権限](/docs/agents/permissions/)」を参照してください。

## 新しいworktreeを準備する {#prepare-a-new-worktree}

新しいworktreeに含まれるのは、ベースブランチの最後のコミットにあるファイルだけです。未コミットの変更は含まれません。`.env`、`node_modules`、ビルド成果物など、Gitが無視するファイルも含まれません。

LeapMuxは、これらのファイルをコピーせず、セットアップコマンドも実行しません。プロジェクトを実行する前に、ターミナルでファイルをコピーして依存関係をインストールするか、先に次のメッセージをエージェントに送ってください。

{{< copy-prompt label="新しいworktreeのエージェントに送る最初のメッセージ" >}}
このフォルダーは新しいGit worktreeです。メインのチェックアウトから.envファイルをコピーしてください。メインのチェックアウトは"git worktree list"で見つけられます。次に、プロジェクトの依存関係をインストールしてください。
{{< /copy-prompt >}}

## 5つのGitモード {#the-five-git-modes}

エージェント用のランチャーとターミナル用のランチャーには、同じGitモードがあります。

| モード | タブが開く場所 | 未コミットの変更の扱い |
| --- | --- | --- |
| **Use Current State** | フォルダーの現在のブランチ | 新しいタブから見えます。 |
| **Switch to Branch** | フォルダーの別のブランチ | Gitが変更を保持するか、切り替えを拒否します。 |
| **Create New Branch** | フォルダーの新しいブランチ | 新しいブランチに移ります。 |
| **Create New Worktree** | 新しいフォルダーの新しいブランチ | 元のフォルダーに残ります。 |
| **Use Existing Worktree** | 既存のworktree | 元のフォルダーに残ります。新しいタブからは、そのworktreeの変更が見えます。 |

**Switch to Branch**と**Create New Branch**は、そのフォルダーのすべてのタブのブランチを変更します。そこで作業しているエージェントは、新しいブランチのファイルで作業を続けます。

エージェントに複数のフォルダーを設定した場合、モードは最初のフォルダーにのみ適用されます。

## チェックアウトのブランチを変更する {#change-the-branch-of-a-checkout}

フォルダーのブランチは、そのフォルダーのタブを開いたまま変更できます。

1. 左サイドバーで、チェックアウトの\ **`⋯`**\ メニューを開きます。エージェントのメッセージ入力欄の下にあるブランチ名をクリックしても、同じメニューが開きます。
2. **Switch to Branch…**、**Create New Branch…**、または**Create New Worktree…**\ を選択します。
3. ブランチを選択し、**Apply**をクリックします。

{{< screenshot src="branch-context-menu" alt="サイドバーのチェックアウトのメニュー。New Tab Here、Pin Checkout、Switch to Branch、Create New Branch、Create New Worktree、Mention in Chat、Move Checkout to New Workspace、Archive Checkout Tabs、Delete Worktreeと、エージェントとシェルの一覧がある画面" caption="左サイドバーのチェックアウトのメニューです。" >}}

別のブランチに切り替える前に、変更をコミットしてください。コミットしない場合、Gitは切り替えを拒否するか、変更を別のブランチに移します。

**Create New Worktree…**\ は、開いているタブを変更しません。worktreeで新しいエージェントタブまたは新しいターミナルタブを開きます。どちらを開くかは、**Open as**で選択してください。

## 作業結果をコミットしてプッシュする {#commit-and-push-the-work}

エージェントにコミットを依頼するか、ターミナルタブで`git`を実行してください。LeapMuxには、プルリクエスト用のコマンドはありません。エージェントにプルリクエストの作成を依頼するか、ターミナルタブで`gh`などのツールを実行してください。

最後のタブを閉じるときやworktreeを削除するときのダイアログには、先に作業を保存するボタンがあります。

- **Commit and Push**は、すべての変更をステージし、`WIP`というメッセージでコミットし、ブランチを`origin`にプッシュします。
- **Push**は、コミットするものがない場合に表示されます。ブランチを`origin`にプッシュします。

次の場合、ダイアログにこれらのボタンは表示されません。

- コミットするものがなく、ブランチのすべてのコミットがすでに`origin`にあります。
- リポジトリに、`origin`という名前のリモートがありません。
- チェックアウトで開いているタブがありません。

Gitはチェックアウトのマシンで動作し、パスワードの入力を求めることができません。非公開のリモートを使う場合は、そのマシンでSSHエージェントまたはGitの認証情報ヘルパーをセットアップしてください。プッシュが60秒以内に終わらない場合、LeapMuxはそのプッシュを停止します。プッシュするデータが多い場合やリモートが低速な場合は、ターミナルタブで`git push`を実行してください。

## メインのチェックアウトのブランチを削除する {#delete-a-branch-of-the-main-checkout}

メインのチェックアウトのブランチを削除すると、フォルダーは残り、別のブランチに切り替わります。タブは開いたままで、切り替え先のブランチで作業を続けられます。

1. 左サイドバーで、メインのチェックアウトの\ **`⋯`**\ メニューを開き、**Delete Branch…**\ を選択します。
2. **Switch this working directory to:**\ から、このフォルダーで次に使うブランチを選択します。
3. **Delete Branch**をクリックし、もう一度クリックして確定します。

削除すると、ほかのローカルブランチ、タグ、リモート追跡ブランチのいずれにも含まれていないコミットが失われる可能性があります。その場合、ダイアログにコミットの数が表示され、ボタンの表示は**Force Delete Branch**になります。先にブランチをプッシュするか、これらのコミットを削除するためのチェックボックスを選択してください。後でブランチを復元するには、「[削除したブランチを復元する](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back)」を参照してください。

## LeapMuxがworktreeを作成できない場合 {#if-leapmux-cannot-create-the-worktree}

- **パスがすでに存在する:** 同じ名前のフォルダーがすでにあります。別のブランチ名を指定するか、**Use Existing Worktree**を選択してください。
- **ブランチがすでに存在する:** 別の名前を指定してください。すでにworktreeがあるブランチを使うには、**Use Existing Worktree**を選択してください。

## 関連ページ {#related}

- [Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/): 最後のタブを閉じたり、worktreeを削除したり、古いworktreeを見つけたりできます。
- [ファイルと差分](/docs/workspace/files-and-diffs/): コミットする前に、チェックアウトの変更を確認します。
- [エージェントを並列で実行する](/docs/guides/parallel-agents/): エージェントごとに1つのworktreeを使う例を、最初から最後まで紹介します。
- [Gitとファイルのコマンド](/docs/reference/commands/git-and-files/): スクリプトからworktreeを作成し、確認します。
