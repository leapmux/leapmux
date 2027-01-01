---
title: "変更をレビューしてコメントを送る"
description: "エージェントがブランチに加えた変更を読み、行ごとにコメントを付け、すべてのコメントを1つのメッセージで送ってから、コミット、プッシュ、プルリクエストの作成を行います。"
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

このガイドでは、同僚の作業と同じように、エージェントの作業をレビューする方法を説明します。差分を読み、行にコメントし、修正を確認して、結果をプッシュします。

{{< video-clip src="review-and-fix" alt="チャットの横に変更の差分が表示され、レビューする人が3行分の行番号をドラッグし、コメントを付けてエージェントのコンポーザーに引用するアニメーション。エージェントが比較処理を修正し、差分がファイルの変更に追従する様子" caption="コメントが1つだけの場合の簡単な方法です。行をメッセージに引用して送り、修正に合わせて差分が更新されるのを確認します。" >}}

## 始める前に {#before-you-begin}

- エージェントがGitリポジトリのブランチでファイルを変更し、ターンを終えていること。変更がコミットされているかどうかは問いません。

## アプリで変更をレビューする {#review-the-change-in-the-app}

1. エージェントのタブを選択します。右側の**Files**セクションに、そのエージェントのフォルダーが表示されます。右サイドバーが隠れている場合は、`⌥⌘]` / `Ctrl+Alt+]`を押します。
2. **Branch**を選択します。`main`などのベースブランチと異なるファイルが、すべて一覧に表示されます。ブランチのコミット、未コミットの変更、新しいファイルが対象です。
3. ファイルをクリックします。差分がタブで開きます。チャットを同時に表示するには、タブバーの**Split Vertically**をクリックします。ファイルのタブを右クリックして**Move to Tile**を選び、空のタイルを選択します。
4. コメントしたい行の行番号（削除された行と追加された行の両方を含む範囲も選択できます）を下にドラッグし、表示された小さなツールバーの**Comment**をクリックします。インラインカード内にMarkdownでコメントを入力し、必要に応じて**Attach File**をクリックしてから**Add Comment**をクリックします。例を次に示します。

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   このコメントは下書きです。まだエージェントには送られません。レンダリングされたMarkdown、HTMLプレビュー、アーティファクト、チャットメッセージ、ターミナルのテキストを選択して、下書きコメントを追加することもできます。

   行の内容を理解できない場合は、**Comment**の代わりに\ **Ask in Side Chat…**\ をクリックします。回答の下にある**Add as Comment**をクリックすると、回答のテキストが入ったコメントの入力が始まります。「[サイドチャットで質問する](/docs/agents/chat/#ask-in-a-side-chat)」を参照してください。
5. ファイル全体を読み終えたら、差分の上にある**Mark Viewed**をオンにします。一覧に、閲覧済みのファイルの数が表示されます。
6. ほかのファイルについても、手順3から5を繰り返します。
7. タイトルバーまたはファイルの下にある**Drafts**を開き（どのタブからでも下書きの確認、編集、該当箇所への移動ができます）、**Target Agent**メニューで送信先を選んで、**Send 3 Comments**のような送信ボタンをクリックします。エージェントに、すべてのコメントが入った1つのメッセージが届き、各コメントには場所、引用部分、添付ファイルが付きます。コメントの量が多い場合は、自動的に順番付きの複数パートに分割されます。
8. 差分を確認します。差分はファイルの変更に追従するため、エージェントが保存するとすぐに修正が表示されます。
9. 閲覧済みにした後で変更されたファイルは、一覧の**Viewed**バッジが消えます。そのファイルをもう一度開き、ファイルの下にある**Since Last Review**をクリックします。差分に、閲覧済みにした後の変更だけが表示されます。
10. **New Terminal**をクリックし、同じフォルダーでターミナルを開いて、`npm test`など、プロジェクトの検証コマンドを実行します。

変更に納得できるまで、この手順を繰り返してください。コメントの下書きではなく、行を引用した1つのメッセージを自分で書いて送る場合は、**Comment**の代わりに**Quote**をクリックしてください。詳しくは、「[ファイルと差分](/docs/workspace/files-and-diffs/#send-lines-to-an-agent)」を参照してください。

レビュー待ちのワークスペースが3つ以上になると、左サイドバーに**127 unreviewed lines in 4 workspaces**のような通知が表示されます。通知をクリックすると、まだレビューしていない行の数がワークスペースごとに表示されます。ワークスペースを選択すると、変更されたファイルの一覧が**Branch**で開きます。「[まだレビューしていない変更を確認する](/docs/workspace/attention/#see-what-you-did-not-review)」を参照してください。

## ベースブランチを選ぶ {#choose-the-base-branch}

LeapMuxは、ブランチを、ベースブランチから分岐した時点のコミットと比較します。そのため、分岐した後にほかの人が`main`に加えた変更は表示されません。

ベースブランチは、`origin`のデフォルトブランチです。リモートリポジトリがない場合は、`main`または`master`です。別のブランチを選ぶには、**4 changed since main**のような、一覧の上のテキストをクリックし、ブランチを選択してください。選択したブランチは、チェックアウトごとに、このデバイスに保存されます。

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

## コマンドラインでの操作 {#from-the-command-line}

エージェントのフォルダーで、LeapMuxのターミナルタブを開いてください。ブランチのファイルを一覧表示し、差分を読みます。`--base`で、ベースブランチを指定します。

```sh
leapmux git review status --base main
leapmux git diff --base main
```

ファイルの12行目から14行目にコメントを書き、別のファイルを閲覧済みにします。コメントと閲覧済みの印は、アプリとコマンドラインで共通です。

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

すべてのコメントを送ります。`rate-limit`は、エージェントのタイトルに置き換えてください。

```sh
leapmux git review send title:rate-limit
```

閲覧済みにした後でファイルが変更された場合、次のコマンドは、その後の変更だけを表示します。

```sh
leapmux git review diff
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
- [Gitのコマンド](/docs/reference/commands/git-and-files/#leapmux-git-review): `leapmux git review`のすべてのオプションを確認します。
- [マージ前に並列作業を検証する](/docs/guides/verify-parallel-work/): 複数のエージェントの変更をまとめて検証します。
