---
title: "マージ前に並列作業を検証する"
description: "複数のブランチの変更を統合し、このマシンまたは別のマシンの一時的なコピーでテストします。ブランチとworktreeは変更されません。"
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

2つのブランチがそれぞれのテストに合格しても、組み合わせると失敗することがあります。たとえば、一方のエージェントが関数の名前を変更し、もう一方のエージェントが古い名前の呼び出しを新しく追加した場合です。Gitは両方の変更を競合なしでマージしますが、`main`でテストが失敗します。

このガイドでは、統合した結果を先にテストする方法を説明します。LeapMuxは、別のコピーでブランチをマージし、そこでテストを実行します。ブランチ、worktree、`main`は変更しません。

例では、「[エージェントを並列で実行する](/docs/guides/parallel-agents/)」のブランチ`rate-limit`と`rate-limit-docs`を使います。

## 始める前に {#before-you-begin}

- 1つのリポジトリにある2つ以上のworktree。各ブランチの作業はコミットされている必要があります。
- プロジェクトの新しいコピーでテストを実行できるコマンド。例では`npm ci && npm test`を使います。
- サブモジュールのないリポジトリ。この検証はサブモジュールに対応していません。

## エージェントに依頼する {#ask-an-agent}

アプリには、この検証用のボタンはありません。最も早い方法は、リポジトリで作業しているエージェントに依頼することです。名前とコマンドは、自分のプロジェクトに合わせて変更してください。

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

[`/leapmux-delegate`](/docs/cli/agent-skills/)を使う場合は、マージする前に、エージェントがこの検証を自動的に行います。

## 自分で検証する {#check-it-yourself}

メインのcheckoutで、LeapMuxのターミナルタブを開いてください。以降のコマンドは、このマシンとこのリポジトリを使います。

1. 両方のブランチが変更したファイルと、マージの競合がないかを確認します。

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   コマンドは、両方のブランチが変更したファイルを一覧表示します。両方のworktreeを示す行は、`clean`または`conflict`で始まります。競合がある場合は、一方のエージェントに、もう一方のブランチをそのエージェントのブランチにマージするように依頼し、最初からやり直します。

2. ブランチを統合し、結果をスナップショットとして保存します。スナップショットにはマージされたファイルが含まれますが、ブランチと履歴は含まれません。ブランチは、指定した順序でマージされます。

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   worktreeにコミットされていない変更がある場合、コマンドは停止します。エージェントにコミットを依頼します。または、`--committed`を追加してその変更を除外するか、`--working`を追加してその変更を含めます。`--working`が新しいファイルを含めるのは、`--include-untracked <path>`を追加した場合に限ります。

3. スナップショットでテストを実行します。

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMuxは、ファイルを一時フォルダーに書き込み、そこでコマンドを実行してから、フォルダーを削除します。成功した場合、コマンドは`passed`と表示し、終了コード0で終了します。失敗した場合は、`failed`とテストの出力の末尾を表示し、終了コード1で終了します。`--require-current`を付けた場合、手順2の後にブランチが変更されていると、終了コード5で終了します。

一時フォルダーに入るのは、Gitが追跡しているファイルだけです。`node_modules`と`.env`はないため、必要なものは実行するコマンドで作成する必要があります。一時フォルダーはサンドボックスではありません。コマンドはユーザーの権限で動作します。

テストに合格したら、通常どおりブランチをマージし、`main`でもう一度テストを実行してください。その間に`main`に新しいコミットが追加された場合や、テストがGitの履歴を読み取る場合に、この確認が重要になります。

## 別のマシンで検証する {#check-it-on-another-machine}

Macで作業していてLinuxでテストしたい場合や、手元のコンピューターが遅すぎる場合に使います。別のマシンは、自分の[Worker](/docs/machines/workers/)である必要があります。そのマシンにリポジトリのコピーは必要ありません。

1. LeapMuxが送信する内容を確認し、マシンの準備ができていることを確認します。この時点では、何も送信されません。

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   最初のコマンドは、すべてのファイルを一覧表示します。誤ってコミットされたシークレットがないか確認します。

2. スナップショットを送信し、そのマシンでテストを実行します。

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

複数のマシンを同時に使うには、`--on`を繰り返し指定してください。テストは、すべてのマシンの準備ができると始まります。

`Ctrl+C`を押しても、終了するのは出力だけで、テストは続行されます。コマンドは、開始時に実行IDを表示します。このIDを使うと、後で結果を確認したり、テストを停止したりできます。

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## 問題が起きた場合 {#if-something-goes-wrong}

- **結果に`cleanup unconfirmed`と表示される:** LeapMuxが、プログラムの終了と一時フォルダーの削除を確認できませんでした。コマンドをもう一度実行する前に、そのマシンを確認してください。
- **実行の開始中に接続が切れる:** `leapmux worktree status <run>`を使ってください。`unknown`と表示された場合、テストが開始されたかどうかをLeapMuxは判断できません。その実行をキャンセルし、新しく実行してください。
- **開始に時間がかかりすぎる:** 各マシンは、転送を含めて15分以内に準備を終える必要があります。遅延が30ミリ秒の接続では、1 GiBの転送だけでこの時間を超えます。転送できる最大サイズは2 GiBです。
- **スナップショットがなくなっている:** LeapMuxは、24時間後にスナップショットを削除します。新しいスナップショットを作成してください。
- **Git LFSのファイルがない:** 一時フォルダーには、小さなポインターファイルだけが入っています。

## 次のステップ {#next-steps}

- [変更をレビューしてコメントを送る](/docs/guides/review-a-change/): マージする前に、各エージェントの変更を確認します。
- [CIからエージェントを実行する](/docs/guides/run-in-ci/): コマンドを入力せずに、プッシュのたびにテストします。
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify): すべてのフラグと、スクリプト用の出力を確認します。
