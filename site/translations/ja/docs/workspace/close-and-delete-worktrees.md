---
title: "Worktreeを閉じる・削除する"
description: "Git worktreeの最後のタブを閉じるときに作業をどうするかを決める方法、コミットを失わずにworktreeを削除する方法、古いworktreeを整理する方法を説明します。"
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

このページでは、[worktree](/docs/workspace/worktrees-and-branches/)を閉じるときや削除するときに失われる可能性があるものと、不要になったworktreeを見つけて削除する方法を説明します。

## チェックアウトの最後のタブを閉じる {#close-the-last-tab-of-a-checkout}

worktreeの最後のタブを閉じようとすると、LeapMuxが**Close Last Tab**ダイアログを開き、作業をどうするかを確認します。

{{< screenshot src="close-last-tab-dialog" alt="未コミットの変更があるworktreeのClose Last Tabダイアログ。強制削除のチェックボックス、「Pin checkout in this workspace」のチェックボックス、Cancel、Commit and Push、Force Delete Worktree、Close Anywayの各ボタンがある画面" caption="タブを閉じる前に、失われる可能性があるものがダイアログに表示されます。" >}}

メインのチェックアウトでは、ブランチの最後のタブを閉じるときに、次のいずれかに当てはまる場合にのみダイアログが開きます。

- チェックアウトに未コミットの変更があります。
- ブランチに、プッシュしていないコミットがあります。
- 上流（upstream）ブランチがすでに存在しません。
- sparse checkoutの場合など、LeapMuxがすべてのファイルを確認できませんでした。

| ボタン | 機能 |
| --- | --- |
| **Cancel** | タブを開いたままにします。 |
| **Commit and Push**または**Push** | 作業を`origin`に保存します。ダイアログは開いたままです。 |
| **Close Anyway** | タブを閉じます。ファイルとブランチはディスクに残ります。 |
| **Delete Worktree**または**Force Delete Worktree** | タブを閉じ、フォルダーとそのブランチを削除します。失われるものについては、[次のセクション](#delete-a-worktree)で説明します。 |

**Close Anyway**と削除ボタンは、クリックした後、確認のためにもう一度クリックする必要があります。タブを閉じた後もサイドバーにチェックアウトの行を残すには、**Pin checkout in this workspace**を選択してください。

子タブがあるタブを閉じようとすると、開いているタブがなくなるworktreeが**Close Tabs**ダイアログに一覧表示されます。**Delete Worktree**または**Force Delete**を選択したworktreeを除き、すべてのworktreeが残ります。

次の場合は、**Close Last Tab**ダイアログを表示せずにタブが閉じます。ファイルとブランチはディスクに残ります。

- マシンがオフラインです。
- タブが、チェックアウトの最上位フォルダーではなく、サブフォルダーで開かれています。
- メインのチェックアウトに未コミットの変更がありません。また、リポジトリに`origin`から取得したブランチがないため、LeapMuxがプッシュしていないコミットを数えられません。

## Worktreeを削除する {#delete-a-worktree}

{{< callout type="warning" >}}
この削除では、`.env`など、Gitが無視するファイルも削除されます。LeapMuxは、これらのファイルについて警告しません。
{{< /callout >}}

1. 左サイドバーで、worktreeの\ **`⋯`**\ メニューを開き、**Delete Worktree…**\ を選択します。
2. ダイアログの内容を読みます。未コミットの変更、失われる可能性があるコミット、閉じるタブが表示されます。
3. **Delete Worktree**をクリックし、もう一度クリックして確定します。

LeapMuxはworktreeのタブを閉じ、そこでまだ回答している[サイドチャット](/docs/agents/side-chats/)をすべて停止してから、フォルダーとそのブランチを削除します。

### 作業が失われる可能性がある場合 {#when-you-can-lose-work}

削除によって作業が失われる可能性がある場合は、ダイアログに理由が一覧表示されます。この場合、チェックボックスを選択しないとworktreeを削除できません。次の場合が該当します。

- worktreeに未コミットの変更があります。
- ほかのローカルブランチ、タグ、リモート追跡ブランチのいずれにも含まれていないコミットが、ブランチにあります。スカッシュマージは新しいコミットを作成するため、元のブランチのコミットは保持されません。
- worktreeに、サブモジュールまたは別のGitリポジトリが含まれています。
- LeapMuxが、すべてのファイルを確認できなかったか、コミットを確認できませんでした。

{{< screenshot src="delete-branch-dialog" alt="未コミットの変更があるDelete Worktreeダイアログ。強制削除が必要だという警告、確認用のチェックボックス、Cancel、Commit and Push、「Close Tabs, Keep Worktree」、Force Delete Worktreeの各ボタンがある画面" caption="LeapMuxは、チェックボックスを選択した後にのみ作業を削除します。" >}}

次のいずれかを選択してください。

- **Commit and Push**または**Push**は、作業を`origin`に保存します。その後は、強制削除を使わずにworktreeを削除できます。
- **Close Tabs, Keep Worktree**は、タブを閉じ、フォルダーを残します。
- **Force Delete Worktree**は、フォルダーとその中のすべての内容、およびブランチを削除します。クリックする前に、失われるものが記載されたチェックボックスを選択してください。コミットしていない変更は復元できません。

### 削除したブランチを復元する {#get-a-deleted-branch-back}

削除が終わると、ブランチの最後のコミットのIDがメッセージに表示されます。このIDを使うと、ブランチとそのコミットを復元できます。

1. メッセージが閉じる前に、メッセージの**Copy Commit ID**をクリックします。
2. リポジトリで`git branch <branch> <commit-id>`を実行します。

復元できるのは、Gitがコミットを削除するまでの間です。Gitは、ブランチの削除からしばらくすると、コミットを削除します。

## 古いworktreeを整理する {#clean-up-old-worktrees}

自分で開いたタブの古いworktreeを、LeapMuxが自動的に削除することはありません。**Close Anyway**でタブを閉じた後も、ワークスペースを削除した後も、worktreeはディスクに残ります。サイドバーに表示されるのは、タブがあるworktreeと、ピン留めしたworktreeだけです。[オートメーションの実行](/docs/automations/runs/#cleanup-of-old-runs)では、自動クリーンアップは変更済みまたは新規のファイルや固有のコミットがあるworktreeを残し、変更のないworktreeを`.leapmux`内の計画や台帳などのGitが無視するファイルと一緒に削除します。

アプリで古いworktreeを1つ削除するには、次の手順に従います。

1. **New Terminal**をクリックし、リポジトリのフォルダーを選択します。
2. ブランチとGitモードが表示されたボタンをクリックし、**Use Existing Worktree**を選択します。
3. 一覧からworktreeを選択し、**Open Terminal**をクリックします。
4. タブを閉じ、ダイアログで**Delete Worktree**をクリックし、もう一度クリックして確定します。ボタンに**Force Delete Worktree**と表示された場合は、[作業が失われる可能性があります](#when-you-can-lose-work)。

複数のworktreeを確認して削除するには、コマンドを使います。リポジトリでターミナルタブを開き、worktreeを一覧表示します。

```sh
leapmux worktree list
```

次に、worktreeを確認してから削除します。例のパスは、一覧に表示されたパスに置き換えてください。

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect`は、未コミットの変更、プッシュしていないコミット、削除によって失われるコミットを表示します。`remove`は、フォルダーとそのブランチを削除します。次の場合は削除せず、何も変更しません。

- タブがworktreeを使っています。アーカイブしたワークスペースのタブも含まれます。
- worktreeに未コミットの変更があります。
- ほかのローカルブランチ、タグ、リモート追跡ブランチのいずれにも含まれていないコミットが、ブランチにあります。スカッシュマージは新しいコミットを作成するため、元のブランチのコミットは保持されません。

フォルダーだけを削除するには、`--keep-branch`を追加してください。`--force`を追加すると、worktreeとそのブランチが、その中のすべての作業と一緒に削除されます。`remove`は、ブランチが指していたコミットのIDと、ブランチを復元するコマンドを出力します。復元できるのは、Gitがコミットを削除するまでの間です。Gitは、ブランチの削除からしばらくすると、コミットを削除します。[`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove)を参照してください。

## 問題が起きた場合 {#if-something-goes-wrong}

### LeapMuxがworktreeを削除できない {#leapmux-cannot-delete-the-worktree}

ダイアログに理由が表示されます。次の場合は、強制削除でも解決しません。

| 理由 | 対処 |
| --- | --- |
| 削除に伴って閉じるタブがピン留めされています。 | 先に[タブのピン留めを解除](/docs/workspace/tabs/#pin-a-tab)します。 |
| Worktreeがロックされています。 | `git worktree unlock <path>`を実行します。 |
| 別のworktreeが中に含まれています。 | 先に内側のworktreeを削除します。 |
| エージェントが追加のフォルダーとして使っています。 | そのエージェントのタブを閉じます。 |
| ブランチがありません（detached HEAD）。 | 先に**Switch to Branch…**\ を選択します。 |
| LeapMuxがworktreeを追跡していません。 | Worktreeの最上位フォルダーでターミナルを開き、もう一度試します。 |

### 削除した後もworktreeが残っている {#the-worktree-is-still-there-after-the-deletion}

LeapMuxは、タブを閉じた後にworktreeをもう一度確認します。その間にエージェントがコミットを作成したりファイルを変更したりした場合、LeapMuxはworktreeを残し、理由を表示します。フォルダー内のサイドチャットが10秒以内に停止しない場合も、LeapMuxはworktreeを残します。「[古いworktreeを整理する](#clean-up-old-worktrees)」の手順に従ってください。

承認待ちの件数が多すぎると、Workerが新しいレビューのリクエストを拒否する場合があります。進行中のレビューを終えるか、有効期限が切れるまで待ってください。その後、新しいレビューをリクエストしてください。

リンクされたworktreeのGit管理ディレクトリにあるファイルは、そのまま残してください。Workerは`leapmux/worktree-id`を使って、選択したworktreeを識別します。`leapmux/removal-<digest>-<suffix>`ファイルは、それぞれ1件の削除操作を識別します。Workerは、タブ用にworktreeを登録せずに削除の準備を進めることもできます。

中断したキャンセル処理をWorkerが再開した時点でworktreeがすでにない場合、Workerは残っているブランチを削除しません。ブランチを確認してから、削除するかどうかを決めてください。

### プッシュ中または削除中に接続が失敗した {#the-connection-failed-during-a-push-or-a-deletion}

LeapMuxは、Gitが処理を完了したかどうかを確認できません。もう一度試す前に、リモートブランチまたはフォルダーを確認してください。

## 関連ページ {#related}

- [Worktreeとブランチ](/docs/workspace/worktrees-and-branches/): worktreeを作成し、作業結果をコミットしてプッシュします。
- [ワークスペースをアーカイブまたは削除する](/docs/workspace/archive-and-delete/): ワークスペースがディスクに残すものを確認します。
- [Gitとファイルのコマンド](/docs/reference/commands/git-and-files/): スクリプトからworktreeを確認し、削除します。
