---
title: "変更をレビューしてコメントを送る"
description: "エージェントが加えた変更の差分を読み、特定の行をコメント付きで送り返し、エージェントによる修正を確認してから、コミット、プッシュ、プルリクエストの作成を行います。"
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

このガイドでは、同僚の作業と同じように、エージェントの作業をレビューする方法を説明します。差分を読み、行にコメントし、修正を確認して、結果をプッシュします。

{{< video-clip src="review-and-fix" alt="チャットの横に変更の差分が表示され、レビューする人が3行分の行番号をドラッグし、コメントを付けてエージェントのcomposerに引用するアニメーション。エージェントが比較処理を修正し、差分がファイルの変更に追従する様子" caption="行番号を下にドラッグし、コメントを付けて行を引用します。エージェントがコードを修正すると、それに合わせて差分も更新されます。" >}}

## 始める前に {#before-you-begin}

- エージェントがGitリポジトリのファイルを変更し、ターンを終えていること。
- 変更がコミットされていないこと。LeapMuxはファイルを最後のコミットと比較するため、コミット済みの変更は差分に表示されません。その場合は、「[エージェントがすでにコミットした場合](#the-agent-already-committed)」を参照してください。

## アプリで変更をレビューする {#review-the-change-in-the-app}

1. エージェントのタブを選択します。右側の**Files**セクションに、そのエージェントのフォルダーが表示されます。右サイドバーが隠れている場合は、`⇧⌘]` / `Ctrl+Shift+]`を押します。
2. **Changed**を選択します。変更されたファイルと新しいファイルが、すべて一覧に表示されます。
3. ファイルをクリックします。差分がタブで開きます。チャットを同時に表示するには、タブバーの**Split Vertically**をクリックし、ファイルのタブを新しいtileのタブバーにドラッグします。
4. コメントしたい行の行番号を下にドラッグし、**Quote**をクリックします。パス、行番号、コードが、エージェントのcomposer（メッセージ入力欄）に入ります。
5. 引用した行の下にコメントを入力します。例を次に示します。

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. ほかの行についても、手順3から5を繰り返します。その後、**Send**をクリックします。
7. 差分を確認します。差分はファイルの変更に追従するため、エージェントが保存するとすぐに修正が表示されます。
8. **New Terminal**をクリックし、同じフォルダーでターミナルを開いて、`npm test`など、プロジェクトの検証コマンドを実行します。

変更に納得できるまで、この手順を繰り返してください。

## コミット、プッシュ、プルリクエストの作成 {#commit-push-and-open-a-pull-request}

エージェントに依頼してください。エージェントは変更の内容を把握しているため、コミットメッセージを書けます。

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMuxには、プルリクエスト用のコマンドはありません。エージェントにプルリクエストの作成を依頼するか、使用しているGitホスティングサービスのツールをターミナルタブで実行してください。GitHub CLIの例を次に示します。

```sh
gh pr create --fill
```

worktreeの最後のタブを閉じると、LeapMuxはフォルダーとブランチをどうするかを確認します。各選択肢については、「[Worktreeを閉じる・削除する](/docs/workspace/close-and-delete-worktrees/)」を参照してください。

## エージェントがすでにコミットした場合 {#the-agent-already-committed}

この場合、**Changed**の一覧は空になります。エージェントのフォルダーでターミナルタブを開き、ブランチを`main`と比較してください。

```sh
leapmux git diff --base main
```

出力には、コミットされていない変更も含まれます。パスと行番号を付けて、コメントを送ってください。次の変更を**Changed**の一覧で確認するには、レビューが終わるまでコミットしないようにエージェントに伝えてください。

## コマンドラインでの操作 {#from-the-command-line}

エージェントのフォルダーで、LeapMuxのターミナルタブを開いてください。差分を読み、エージェントを一覧表示します。

```sh
leapmux git diff --base main
leapmux agent list
```

コメントを送ります。`rate-limit`は、エージェントのタイトルに置き換えてください。`--wait`を付けると、エージェントの作業が終わったときに回答が出力されます。

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
```

結果を確認し、コミットして、ブランチをプッシュします。

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## 次のステップ {#next-steps}

- [セカンドオピニオンを得る](/docs/guides/second-opinion-review/): 自分でレビューする前に、別のエージェントに変更をレビューさせます。
- [ファイルと差分](/docs/workspace/files-and-diffs/): ステージ済みの変更、分割表示、ほかの種類のファイルを扱います。
- [マージ前に並列作業を検証する](/docs/guides/verify-parallel-work/): 複数のエージェントの変更をまとめて検証します。
