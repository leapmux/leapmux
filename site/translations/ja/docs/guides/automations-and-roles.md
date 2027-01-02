---
title: "ロールを使って定期作業を自動化する"
description: "リポジトリのロール、起動時のデフォルト、共有メモリ、オートメーションを組み合わせて、失敗したCIの修正、朝のダイジェスト送信、Dependabotのプルリクエストのトリアージを自動化します。"
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

このガイドでは、[リポジトリのロール](/docs/workspace/shared-memory/#share-roles-in-a-repository)、[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)、[共有メモリ](/docs/workspace/shared-memory/)、[オートメーション](/docs/automations/)を組み合わせて、Gitリポジトリ向けの1つの定期実行構成を作ります。完了すると、自分のマシンが`main`のCIを監視し、平日の朝にダイジェストを送り、Dependabotのプルリクエストを自動でトリアージするようになります。

## 始める前に {#before-you-begin}

次のものが必要です。

- 1つ以上のコーディングエージェントがインストールされ、サインイン済みのオンラインのマシン（Worker）
- そのマシン上のGitチェックアウト（例: `~/src/payments-api`）。GitHub CLI（`gh`）にサインインしている必要があります。
- **Preferences → Memory**でオンにした[共有メモリ](/docs/workspace/shared-memory/#turn-the-shared-memory-on)。各実行で、リポジトリに関する情報と指示を共有するために使います。
- **Preferences → Agents**の**New automations**に設定した[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)（デフォルト: **Smart**の権限）。ロールは設定されている項目だけを上書きし、残りの項目には起動時のデフォルトが使われます。

## 1. `.leapmux/conf/roles.yaml`で再利用可能なロールを定義する {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

すべてのオートメーションとチームメンバーが同じロールを共有できるよう、リポジトリのルートに`.leapmux/conf/roles.yaml`を作成します。各ロールには、`when`（エージェントやスキルがいつそのロールを選ぶかを判断するため）、`instructions`、および優先順位順に並べたフォールバック用の`agents`一覧を記述します。LeapMuxは、一覧の中でそのマシンにインストールされていて許可されている最初のエージェントを起動します。

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

LeapMuxがファイルをエラーなしで読み取れることを確認します。

```sh
leapmux role list --dir ~/src/payments-api
```

originが`repository`の`CI Fixer`、`Reviewer`、`Morning Digest`が表示されます。

## 2. 3つのオートメーションファイルを作成する {#2-write-three-automation-files}

各オートメーションをYAMLファイルとして保存します。`~/src/payments-api`はWorker上の自分のチェックアウトのパスに置き換え、`zone`は自分のIANAタイムゾーンに変更してください。

オートメーションファイルでは、`agent.worktree`が**Create New Worktree**の**Branch prefix**（ブランチの接頭辞）を設定します。LeapMuxは各実行のブランチ名に日時を追加するため、`worktree: automation/ci`を指定すると`automation/ci-`で始まるブランチが作成されます。

### `main`の壊れたCIを修正する {#fix-broken-ci-on-main}

このオートメーションは、10分ごとに`main`のCIを確認します。チェックは、`gh`が失敗した場合は`126`で終了するため、ネットワーク断でエージェントが起動することはありません。CIが成功した場合や、`automation/ci-*`のプルリクエストがすでにレビュー待ちの場合は`0`で終了し、CIが失敗した場合は`1`で終了します。`notify_when_done: false`を指定しているため、エージェントが`leapmux notify`を呼び出さない限り、問題なく終了した実行はサイドバーに表示されません。

`ci-fixer.yaml`として保存します。

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
      run=$(gh run list --branch main --workflow CI --event push --limit 1 \
        --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
      open=$(gh pr list --state open --limit 100 --json headRefName,url \
        --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
      case $run in
        failure*|timed_out*|startup_failure*) ;;
        *) exit 0 ;;
      esac
      [ -z "$open" ] || exit 0
      echo "CI failed on main: ${run#* }"
      exit 1
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### 平日朝のリポジトリダイジェスト {#weekday-morning-repository-digest}

このオートメーションは、平日の`09:00`に最大15分間のランダムな遅延（`random_delay: 15m`）を付けて実行されます。`notify_when_done: true`を指定しているため、ダイジェストの準備ができると、終了した実行が「[対応が必要なタブ](/docs/workspace/attention/)」に表示されます。

`morning-digest.yaml`として保存します。

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### `only_if`でDependabotのプルリクエストをトリアージする {#triage-dependabot-pull-requests-with-only_if}

このオートメーションは、オープン中のDependabotのプルリクエストが1件以上ある場合に限り、毎日`09:00`に実行されます。`only_if`では、終了コード`0`で実行を開始し、`1`で実行をスキップし、`gh`が失敗した場合は`2`でエラーを報告します。

`dependabot-triage.yaml`として保存します。

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. オートメーションをテスト、作成、実行する {#3-test-create-and-run-the-automations}

作成する前に、各ファイルをテストします。`leapmux automation test --file <path>`は、エージェントを起動せずにYAMLを検証し、ロールが解決できるかを確認し、すべての`check`コマンドと`only_if`コマンドを実行します。

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

各コマンドが期待どおりの終了コードと出力を表示することを確認します。その後、Workerにオートメーションを作成します。

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

スケジュールを待たずに一連の流れを確認するため、手動で1回実行を開始します。

```sh
leapmux automation run "Morning repository digest"
```

各オートメーションは左サイドバーに専用のワークスペースとして表示され、手動実行によって**Morning repository digest**の中にタブが開きます。

## 4. 実行を確認し、エージェントによる変更をレビューする {#4-inspect-runs-and-review-agent-changes}

- **実行を確認する:** 左サイドバーでオートメーションのワークスペースの\ **`⋯`**\ メニューを開いて**Show Runs…**\ を選択する（または`leapmux automation runs "Fix CI on main"`を実行する）と、各実行の状態、経過時間、残されたworktreeを確認できるほか、**Pause**や**Run Now**も操作できます。
- **エージェントによるオートメーションの変更をレビューする:** エージェントがオートメーションを作成、編集、または削除すると、「[対応が必要なタブ](/docs/workspace/attention/)」に**New Automation**、**Changed Automation**、または**Deleted Automation**が表示されます。変更されたすべての項目を確認するには**Review…**\ を、以前のバージョンを復元するには**Restore**をクリックしてください。
- **エージェントによるロールと起動時のデフォルトの変更をレビューする:** エージェントがアカウントのロールを作成・編集・削除したり、指示を編集したり、共有メモリのオン・オフを切り替えたり、起動時のデフォルトを変更したりすると、変更はすぐに適用され、**Tabs That Need You**にカードが表示されます。累計の変更内容と以前のバージョンを確認するには**Review…**\ を、元に戻す（ロールと一緒に削除されたエントリーの復元を含みます）には**Restore**を、現在の状態を維持するには**Acknowledge**をクリックしてください。
- **新しいオートメーションの作成をエージェントに任せる:** **Preferences → Developer Tools**で「[Agent Skills](/docs/cli/agent-skills/)」をインストールし、任意のエージェントタブで`/leapmux-automations`を呼び出して希望するスケジュールやチェックを伝えてください。エージェントがYAMLを作成し、`leapmux automation test --file <path>`ですべてのチェックをテストしたうえで、オートメーションを作成します。

## 次のステップ {#next-steps}

- [オートメーションを作成する](/docs/automations/create-an-automation/): **New Automation**フォームのすべてのオプションを確認します。
- [チェックと条件](/docs/automations/checks/): 終了コード、シェルのルール、さらに多くの検証済みの例を確認します。
- [実行、クリーンアップ、エージェントによる変更](/docs/automations/runs/): 保持設定、worktreeのクリーンアップ、フォルダーの信頼を確認します。
- [共有メモリとロール](/docs/workspace/shared-memory/): アカウントのロール、共有メモリの適用範囲、**Tidy Up Regularly…**\ を確認します。
