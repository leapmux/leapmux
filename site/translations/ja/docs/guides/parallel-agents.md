---
title: "エージェントを並列で実行する"
description: "1つのタスクを2つのエージェントに分担させ、それぞれに専用のGit worktreeを用意します。質問に答え、両方の結果をレビューしてマージし、最後に後片付けをします。"
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

このガイドでは、1つのタスクを、同時に作業する2つのエージェントに分担させます。各エージェントは、専用のGit worktreeを使います。Git worktreeは、専用のブランチを持つ別のフォルダーです。そのため、エージェントが互いのファイルを上書きすることはありません。

この例では、Webサービスのログインにレート制限を追加します。Claude Codeがコードを書き、Codexがドキュメントを書きます。

## 始める前に {#before-you-begin}

- 1つ以上のコミットがあるGitリポジトリ。エージェントを実行するマシンに必要です。
- LeapMuxで動作する2つのエージェント。同じエージェントを2つ起動することもできます。
- 異なるファイルを変更する2つのタスク。複数のエージェントが同じ行を変更すると、マージするときに競合が発生します。

## アプリでの操作 {#in-the-app}

1. タブバーの**New Agent**をクリックするか、`⌘N` / `Ctrl+N`を押し、リポジトリのフォルダーを選択します。
2. `main · Use Current State`のようにブランチが表示されたボタンをクリックし、**Create New Worktree**を選択します。
3. **Branch name**に`rate-limit`を入力し、**Base branch**が`main`であることを確認します。
4. メッセージ入力欄の下でClaude Codeを選択し、**Keep Draft**を選択します。
5. 1つ目のタスクを入力し、**Send**をクリックします。

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   エージェントはバックグラウンドで起動し、ランチャーは開いたままになります。
6. **Branch name**に`rate-limit-docs`を入力し、Codexを選択して、2つ目のタスクを入力し、**Send**をクリックします。

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

左サイドバーに、ブランチごとの行と、そのエージェントのタブが表示されます。その間、別の作業を進められます。`⇧⌘A` / `Ctrl+Shift+A`を押すと、対応が必要な次のタブに移動します。そのタブの質問に答えるか、承認リクエストに応答してください。

両方のエージェントの作業が終わったら、次の手順で作業を完了します。

1. 各ブランチをレビューします。方法については、「[変更をレビューしてコメントを送る](/docs/guides/review-a-change/)」を参照してください。
2. 各エージェントに、作業のコミットを依頼します。
3. メインのチェックアウトでターミナルタブを開き、ブランチをマージします。`npm test`は、プロジェクトの検証コマンドに置き換えます。

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. 各エージェントのタブを閉じ、ダイアログで**Delete Worktree**を選択します。マージした後は不要になるブランチも、同時に削除されます。

## 調整役のエージェントに任せる {#with-one-coordinator}

1つのエージェントに、これらの手順を任せられます。[Agent Skillsをインストール](/docs/cli/agent-skills/)し、リポジトリでエージェントを1つ起動して、次のメッセージを送ってください。

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

新しいエージェントは、調整役のエージェントの下に子タブとして開きます。調整役のエージェントは、新しいエージェントからの定型的な質問に答え、その変更をレビューし、リスクのある操作の前にはユーザーに確認します。複数のエージェントを設定した[ロール](/docs/workspace/shared-memory/#give-an-agent-a-role)を定義している場合は、そのロールを使って複数のエージェントにアプローチを比較させることもできます。

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="1つのエージェントが自分のタイルをグリッドに分割し、3つのエージェントを子タブとして、それぞれ専用のGit worktreeで起動するアニメーション。子タブがサイドバーで最初のエージェントの下に並び、それぞれがファイルを編集し、最初のエージェントが結果を報告する様子" caption="1つのエージェントがほかの3つを起動し、完了を待って、結果を報告します。" >}}

## コマンドラインでの操作 {#from-the-command-line}

メインのチェックアウトで、`main`ブランチに切り替えた状態で、LeapMuxのターミナルタブを開いてください。以降のコマンドは、このマシンとこのリポジトリを使います。

両方のエージェントを起動し、IDを保存します。

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

各エージェントは[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)（デフォルトは**Smart**の権限）で起動するため、エージェントからの質問が減ります。詳細については、「[権限と承認](/docs/agents/permissions/)」を参照してください。

各エージェントが作業を終えるか、回答を必要とするまで待ちます。

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

2つ目のコマンドがリクエストを表示した場合は、エージェントのタブ、または`leapmux agent approve "$A"`で応答してください。その後、両方のコマンドをもう一度実行してください。

両方の変更を確認し、マージして、検証コマンドを実行します。

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

タブを閉じ、worktreeとそのブランチを削除します。マージもプッシュもしていないブランチのコミットなど、ほかの場所に存在しないコミットがある場合、`worktree remove`は何も削除せずに終了します。

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## 次のステップ {#next-steps}

- [マージ前に並列作業を検証する](/docs/guides/verify-parallel-work/): `main`を変更する前に、統合した結果をテストします。
- [セカンドオピニオンを得る](/docs/guides/second-opinion-review/): 別のエージェントに結果をレビューさせます。
- [Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/): 作業を残すか削除するかを決め、古いworktreeを見つけます。
