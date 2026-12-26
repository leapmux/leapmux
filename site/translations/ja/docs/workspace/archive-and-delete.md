---
title: "ワークスペースをアーカイブまたは削除する"
description: "ワークスペースをアーカイブして会話履歴を残す方法と、削除する方法を説明します。ディスクに残るもの、共有メモリのエントリーの扱い、元に戻す方法も取り上げます。"
type: docs
weight: 7
source_blob: 799e0ee45151fab4a82fa69625d9eb7a69bad8a3
---

作業が終わったワークスペースは、アーカイブまたは削除して片付けます。このページでは、アーカイブと削除を比較し、それぞれの場合に何が残るかを説明します。

## アーカイブと削除の違い {#archive-or-delete}

会話履歴を残しておきたい場合は、ワークスペースをアーカイブしてください。必要がなければ、削除してください。

| | **Archive** | **Delete** |
| --- | --- | --- |
| 動作中のエージェントとターミナル | 停止する | 停止する |
| タブ、会話履歴、レイアウト | 読み取り専用で残る | 失われる |
| [共有メモリ](/docs/workspace/shared-memory/)のエントリー | 残るが、どのエージェントにも渡されない | 扱いを選択できる |
| ファイル、ブランチ、worktree | ディスクに残る | ディスクに残る（削除を選択したスクラッチフォルダーを除く） |
| 元に戻す方法 | **Unarchive** | なし |

{{< callout type="warning" >}}
ワークスペースの削除は元に戻せません。
{{< /callout >}}

1. ワークスペースの\ **`⋯`**\ メニューを開きます。
2. **Archive**または**Delete**を選択します。
3. ダイアログで確定します。

ワークスペースを**Archived**セクションにドラッグすることもできます。その場合も、同じダイアログが開きます。

その時点でマシンがオフラインの場合、そのマシンのエージェントとターミナルは、マシンが再び接続したときに停止します。

## アーカイブしたワークスペースで作業を続ける {#continue-an-archived-workspace}

アーカイブしたワークスペースは、**Archived**セクションに移動します。会話履歴は読めますが、メッセージを送信したり、タブを開いたり、ブランチを変更したりすることはできません。

作業を続けるには、ワークスペースのメニューで**Unarchive**を選択してください。LeapMuxは、エージェントをもう一度起動し、キューを再開します。アーカイブによって停止したターンは再開されないため、エージェントに作業を続けるように伝えてください。ターミナルで新しいシェルを起動するには、そのターミナルで`Enter`を押してください。

**Archived**の横にある\ **`⋯`**\ メニューには、さらに2つのコマンドがあります。**Unarchive All**は、アーカイブしたすべてのワークスペースを元に戻します。**Empty Archive…**\ は、アーカイブしたすべてのワークスペースを削除し、それらのエントリーを共有メモリの**Deleted**に移動します。

## 一緒に削除するものを選ぶ {#decide-what-a-deletion-takes-with-it}

ワークスペースに次のものがある場合は、削除のダイアログで、その扱いを選択します。

- **共有メモリのエントリー:** ワークスペースで使っているリポジトリに移動するか、削除します。削除したエントリーは、共有メモリの**Deleted**に{{< duration account-store-retention >}}間残ります。ワークスペースの指示は、ワークスペースと一緒に削除されます。
- **[スクラッチフォルダー](/docs/agents/start-an-agent/#work-without-a-project):** チェックボックスを選択すると、フォルダーも削除されます。フォルダーの中のファイルがすべて削除され、元に戻せません。マシンがオフラインの間、このチェックボックスは表示されません。

ワークスペースを削除しても、そのworktreeはディスクに残ります。worktreeを削除するには、「[古いworktreeを整理する](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)」を参照してください。

## コマンドラインを使う {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete`は、ワークスペースのエントリーも削除します。残したいエントリーがある場合は、先に`leapmux memory move <entry> --to repository`で移動してください。

## 関連ページ {#related}

- [ワークスペースを管理する](/docs/workspace/workspaces/): ワークスペースを作成したり、サイドバーで見つけたりします。
- [停止する条件と動き続ける条件](/docs/machines/keep-agents-running/): エージェントが停止するそのほかのケースを確認します。
- [Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/): 古い作業のファイルを削除します。
