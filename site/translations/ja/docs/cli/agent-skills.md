---
title: "Agent Skills"
description: "コーディングエージェントがLeapMuxを使えるようにします。タスクの分割、セカンドオピニオン、作業の引き継ぎ、アーティファクトの公開を依頼する方法と、スキルのインストールと更新の方法を説明します。"
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Agent Skillsを使うと、手動で行うLeapMuxの操作を、1つのエージェントが実行できるようになります。エージェントは、ほかのエージェントを起動し、完了を待ち、質問に答え、それぞれの作業を統合します。スキルとは、コーディングエージェントが必要なときに読む、指示が書かれたテキストファイルです。LeapMuxには8つのスキルが含まれています。

## 依頼できること {#what-you-can-ask-for}

先に「[スキルをインストールする](#install-the-skills)」の手順を実行してください。その後、次のようなメッセージをLeapMuxのエージェントに送ります。

| 目的 | 送るメッセージ | 起こること |
| --- | --- | --- |
| 大きなタスクを早く終える | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | 各エージェントは専用のworktreeを使い、子タブとして開きます。依頼したエージェントが、統合した結果をレビューしてテストします。 |
| セカンドオピニオンを得る | `/leapmux-review --role Reviewer Review the change on this branch against main` | [ロール](/docs/workspace/shared-memory/#give-an-agent-a-role)または異なるモデルベンダーから選ばれた1つ以上のエージェントが変更をレビューします（`--role <role>`、`--reviewers 2`、または`--provider`を指定します）。依頼したエージェントが、報告された問題を統合して1つずつ確認します。 |
| 難しい問題について判断する | `/leapmux-council --role Architect Why does this test fail only on Linux?` | 2つ以上のエージェント（指定したプロバイダー、`--members <n>`を上限とするロール内の利用可能なすべてのエージェント、または異なるベンダーの候補）が、同じ問題を同時に検討します。依頼したエージェントが、それぞれの回答をコードと照らし合わせます。 |
| 別のエージェントで続ける | `/leapmux-handoff --provider codex Finish the tests` | 作業の要約を受け取った新しいエージェントが起動し、依頼したエージェントは停止します。 |
| 計画、レポート、モックアップを残す | `/leapmux-artifacts Write a migration plan` | 結果が、バージョンを持つ[アーティファクト](/docs/workspace/artifacts/)として開きます。 |
| スケジュールに従って、またはチェックの失敗時に作業を実行する | `/leapmux-automations Fix CI when main breaks` | 依頼したエージェントがYAMLのオートメーションを作成し、チェックコマンドをテストして、Workerに保存します。 |
| LeapMuxについて調べる、または問題を解決する | `/leapmux-help Why is my machine offline?` | 依頼したエージェントがこのドキュメントを読み、何も変更せずに状況を確認します。 |

複数のエージェントが連携する場合、各エージェントは[タブのタイトルの横に表示されるステータス](/docs/cli/inside-a-tab/#tell-the-user-what-happens)で作業内容を示せます。組み込みのスキルは、各ターンの終了時にこの一時的なステータスを消去します。作業を取りまとめるエージェントのタブに表示される件数は、現在の工程だけを対象としています。たとえば、`2/3 reviews`は、3つのレビュアーのうち2つがレポートを提出したことを意味します。作業を取りまとめるエージェントは、このあと指摘内容を確認する必要があります。

8つ目のスキル`leapmux`は、`leapmux`コマンドの使い方を説明します。ほかのスキルは、このスキルを使います。「ターミナルを開いて開発サーバーを起動してください」のように別のことを依頼した場合も、エージェントはこのスキルを読みます。

- `/`で始まるメッセージをエージェントが認識しない場合は、「leapmux-delegateスキルを使って、このタスクを分割してください」のように、通常の文で依頼してください。
- 選択したロールまたは明示的なフラグで設定されている場合を除き、スキルが起動するエージェントは、**Agents that an agent opens**の[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)（デフォルトは**Smart**の権限）に従います。
- `--provider`も`--role`も指定しない場合、`/leapmux-review`と`/leapmux-council`は、異なるベンダーの候補にフォールバックする前に、ロールの**When to use it**の説明を確認します。
- スキルは`leapmux`コマンドを使います。LeapMux Desktopの`.AppImage`では、このコマンドが含まれていないため、スキルは動作しません。

「[エージェントを並列で実行する](/docs/guides/parallel-agents/)」と「[セカンドオピニオンを得る](/docs/guides/second-opinion-review/)」に、最初から最後までの例があります。

## 自作のスキルでマイルストーンを表示する {#show-milestones-in-your-own-skills}

タスクのマイルストーンをエージェントに伝えてください。「[タブのステータス](/skills/leapmux/references/tab-status.md)」では、スキルが別のスキルを呼び出す場合や承認を待つ場合も含め、マイルストーンの報告方法を説明しています。スキルを一度もインストールしたことがなくても、このガイドはCLIに含まれています。

`AGENTS.md`など、エージェントへの指示を書くファイルに、次のルールを追加できます。

> 手順書や作業指示でタブに表示するマイルストーンが指定されていて、`LEAPMUX_CONTROL_SOCK`に空でない値が設定されている場合は、`leapmux guide tab-status`を実行し、マイルストーンのルールに従ってください。進捗を報告するのは、自分のタブでその作業を実行するエージェントだけです。

次に、スキルやタスクの説明にマイルストーンを記載してください。リリースの場合は、たとえば次のように指示します。

> `release`として進捗を報告してください。0%で`Preparing`と表示してください。20%から80%までは`Verifying`と表示し、完了したチェックの数に応じて進捗率を更新してください。80%で`Publishing`と表示してください。公開に成功した場合に限り、進捗率を100%にして`Released`と表示してください。

ステータスを設定するコマンドはエージェントが実行します。最終結果は、誰かがステータスを置き換えるか消去するまで、タブに表示されます。タブが閉じた場合や、そのタブのWorkerが停止した場合も、表示は消えます。

## スキルをインストールする {#install-the-skills}

エージェントを実行するマシンごとに、**Preferences → Developer Tools**でスイッチ**Coding agents**をオンにしてください。手順と、スキルを修復または削除する方法については、「[開発者ツールをセットアップする](/docs/cli/developer-tools/)」を参照してください。その後、新しいエージェントを起動してください。すでに動作しているエージェントは、新しいスキルを読み込まないことがあります。

{{< screenshot src="preferences-agent-skills" alt="1台のマシンのスイッチTerminalとCoding agentsを表示した、PreferencesのDeveloper Toolsページ" caption="スイッチCoding agentsをオンにすると、このマシンにすべてのスキルがインストールされます。" >}}

### 一部のスキルだけをインストールする {#install-only-some-of-them}

`leapmux skill install`を使うと、より細かく指定できます。

```sh
# 2つのスキルを、すべてのプロジェクト向けにインストールする
leapmux skill install leapmux-review leapmux

# すべてのスキルを、現在のフォルダーのリポジトリだけにインストールする
leapmux skill install --all --scope project

# すべてのスキルを別のマシンにインストールし、自動更新を有効にする
leapmux skill install --all --worker name:build-box --auto-sync
```

LeapMuxが起動時にホームフォルダーのスキルを更新するのは、そのマシンのスイッチ**Coding agents**がオンの場合と、`--worker`と`--auto-sync`を指定してインストールした場合です。そのほかの場合は、LeapMuxを更新した後に、コマンドをもう一度実行してください。リポジトリにインストールした場合は、常にこの操作が必要です。`leapmux skill status`は、どのスキルが古いかを表示します。

### スキルの保存先 {#where-the-skills-go}

| `--target` | フォルダー | `--target`を省略した場合に使用するか |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | 常に使用 |
| `claude` | `~/.claude/skills`、または`CLAUDE_CONFIG_DIR`の中の`skills` | `~/.claude`が存在する場合 |
| `codex` | `~/.codex/skills` | フォルダーが存在する場合 |
| `antigravity` | `~/.gemini/config/skills` | フォルダーが存在する場合 |
| `hermes` | `~/.hermes/skills`、または`HERMES_HOME`の中の`skills` | フォルダーが存在する場合 |
| `dir:<path>` | 自分のコンピューターにある、任意のフォルダー | 使用しない |

`--scope project`を指定すると、`.agents/skills`や`.claude/skills`など、リポジトリの中のフォルダーが使われます。スキルをチームで共有するには、これらのフォルダーをコミットしてください。

### LeapMuxを使わずにインストールする {#install-without-leapmux}

`npx skills add leapmux/leapmux`は、GitHubリポジトリからスキルをインストールします。これは、リポジトリにある最新バージョンのスキルです。そのため、使用中のLeapMuxにない機能の説明が含まれることがあります。

## スキルを変更する {#change-a-skill}

インストールしたファイルは編集できます。LeapMuxは、ユーザーが変更したファイルを置き換えません。そのため、そのファイルは更新もされません。

- 変更したファイルを元のファイルと比較するには、`leapmux skill diff leapmux-review`を実行します。アプリでは、**Developer Tools**でマシンの行を開き、**View Diff**を選択します。
- 元のファイルに戻すには、アプリで**Reset to Bundled**を選択するか、`leapmux skill install leapmux-review --force`を実行します。アプリは、先に変更済みファイルのバックアップを保存します。
- スキルを削除するには、`leapmux skill uninstall leapmux-review`を実行します。`--dry-run`を付けると、コマンドが削除するものを事前に確認できます。

## スキルを読む {#read-a-skill}

`leapmux skill show leapmux-review`は、スキルをシェルに出力します。`leapmux guide`は、`leapmux`スキルの全体、またはその1つのセクションを出力します。すべてのスキルは、ここでも読めます。

| スキル | スキルの追加ページ |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [エージェントの選び方](/skills/leapmux/references/choose-agents.md)、[タブのステータス](/skills/leapmux/references/tab-status.md)、[エージェントの監督](/skills/leapmux/references/supervise-agents.md)、[Worktree](/skills/leapmux/references/worktree-coordination.md)、[統合した作業の確認](/skills/leapmux/references/integration-verification.md)、[リモートコマンド](/skills/leapmux/references/remote-execution.md)、[ブラウザーコマンド](/skills/leapmux/references/browser.md)、[共有メモリ](/skills/leapmux/references/memory.md)、[コマンドの詳細](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [形式と上限](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [チェックコマンドと完全なファイル例](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [レビューのスキーマ](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [相互検証](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## このドキュメントをエージェントに渡す {#give-an-agent-these-docs}

スキルがないエージェントも、ドキュメントをMarkdownとして読めます。[llms.txt](/llms.txt)に、すべてのページとすべてのスキルの一覧があります。

## 関連ページ {#related}

- [コマンドラインを使う](/docs/cli/cli-guide/): スキルが使うコマンドを説明します。
- [タブの中で使うコマンド](/docs/cli/inside-a-tab/): タブの中のエージェントにできることと、できないことを確認します。
- [スキルのコマンド](/docs/reference/commands/devtools/): `leapmux skill`のすべてのフラグを調べます。
