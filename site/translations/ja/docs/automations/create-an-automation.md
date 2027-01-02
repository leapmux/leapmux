---
title: "オートメーションを作成する"
description: "LeapMuxでオートメーションを作成します。スケジュールやチェック、ランダムな遅延、Only if条件、QuietとTell Meの設定、CLIからの実行方法を説明します。"
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

オートメーションを作成すると、スケジュール、チェックの結果、Webhookに応じて、エージェントを起動したり、ターミナルでコマンドを実行したりできます。手動でも実行できます。

## 始める前に {#before-you-begin}

次のものが必要です。

- オンラインのマシン（Worker）。エージェントを使う場合は、エージェントのプログラムをインストールしてサインインしてください。
- 作業フォルダー、または実行ごとに空の新しいフォルダーを作る**Scratch**

## アプリで作成する {#create-one-in-the-app}

1. 左サイドバーの**Workspaces**の横にある\ **`⋯`**\ メニューを開いて**New Automation…**\ を選択するか、[コマンドパレット](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)から**New Automation…**\ を実行します。
2. オートメーションの**Name**を入力します。保存すると、LeapMuxはこの名前でワークスペースを作成します。
3. **Starts on**の下で、1つ以上のイベントを追加します。
   - **Time:** `weekdays 09:00`や`0 */6 * * *`などのスケジュール、タイムゾーン、**Start**の遅延、マシンがオフだった場合の動作（**Missed**）を設定します。
   - **Check:** コマンドと実行間隔を設定します。詳しくは、「[チェックと条件](/docs/automations/checks/)」を参照してください。
   - **Webhook:** 外部システムがLeapMuxに通知したときに実行を開始するHTTPSエンドポイントです。詳しくは、「[Webhookから起動する](#start-from-a-webhook)」を参照してください。
4. **Each run starts**で**Agent**または**Terminal**を選択します。マシン、フォルダー、Gitモードを選択します。
   - **Create New Worktree**と**Create New Branch**では、**Branch prefix**（ブランチの接頭辞）を入力します。実行ごとに、この接頭辞で始まる一意のブランチが作成されます。
   - エージェントを起動する場合は、新しいオートメーション用の[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)（エージェント、モデル、推論強度、権限）が適用されます。フォーム内で変更できます。
   - ロールは、自分のアカウント、またはリポジトリの`.leapmux/conf/roles.yaml`から選べます。各実行では、新しく作成されるworktreeではなく、オートメーションの作業フォルダーから`.leapmux/conf/roles.yaml`を読み取ります。
5. タスクを指定します。
   - **Agent**の場合は、ロール、エージェント、権限を選択します。指示はMarkdownで記述します。指示の先頭にスラッシュコマンドを書いても、コマンドとしては実行されません。
   - **Terminal**の場合は、シェルを選択してコマンドを入力します。WorkerはユーザーのOSアカウントでコマンドを直接実行します。シェルには保存したコマンドが渡されます。チェックの出力やWebhookのテキストは渡されません。
6. **Run Options**の横にある**Change…**\ をクリックし、条件、制限時間、通知を設定します。
7. **Create Automation**をクリックします。

{{< screenshot src="automation-form" alt="オートメーションのフォーム。上部にNameとStarts onのイベント、下部にマシン、フォルダー、Scratch、Gitモード、Branch prefix、Base branch、指示を含むEach run startsが表示された画面" caption="オートメーションのフォームです。上部にNameとStarts onのイベント、下部にEach run startsがあります。" >}}

オートメーションを後から編集するには、サイドバーにあるそのワークスペースの\ **`⋯`**\ メニューを開き、**Edit…**\ を選択してください。オートメーションのタブで**Configuration**が開きます。イベントを待たずに今すぐ実行を始めるには、同じメニューで**Run Now**を選択してください。エージェントを起動する場合は、**Run Now with Text…**\ でメッセージを追加できます。

## スケジュール、チェック、条件を組み合わせる {#combine-schedules-checks-and-conditions}

1つのオートメーションには、**Starts on**の下に複数のイベントを追加できます。また、**Run Options**の下に1つの**Only if**コマンドを設定できます。

| やりたいこと | 設定方法 |
| --- | --- |
| 複数のイベントのいずれかが発火したときに起動する（**OR**） | **Starts on**の下に複数のイベントを追加します。各イベントがそれぞれ個別に実行を開始します。 |
| 2つのチェックまたは条件の両方が満たされたときに限り起動する（**AND**） | 1つのチェックコマンドまたは**Only if**の中で、`&&`でつなげます。 |

**Create New Worktree**または**Scratch**では、同じオートメーションの異なるイベントを並行して実行できますが、1つのイベントの実行同士が重なることはありません。共有フォルダーでは、同時に動作できる実行は1つだけです。実行が動作している間にチェック、スケジュール、**Run Now**がどのように動作するかについては、「[重なる実行](/docs/automations/runs/#overlapping-runs)」を参照してください。

### Start（ランダムな遅延）で実行を分散する {#spread-runs-with-start-random-delay}

時間イベントの**Start**では、予定時刻の後に**Up to 15 Minutes Later**などのランダムな遅延の幅を設定できます。LeapMuxは、実行ごとにその時間幅の中からランダムな開始時刻を選びます。これにより、正時に設定した複数のスケジュールが同時に外部サービスへアクセスするのを防ぎます。

### Only ifで実行を制御する {#control-runs-with-only-if}

**Only if**は、スケジュールまたはチェックによる各実行の前に実行されるコマンドです。終了コード`0`で実行を開始し、`1`で実行をスキップし、`2`以上はエラーとして扱います。

- 条件は各実行の前に評価されるため、チェックイベントではチェック間隔ごとに実行されることがあります。
- **Run Now**は条件を確認せず、そのまま実行を開始します。
- エラーを隠さずに**Only if**コマンドを書く方法については、「[チェックと条件](/docs/automations/checks/)」を参照してください。

## Webhookから起動する {#start-from-a-webhook}

Webhookイベントは、外部のスクリプト、CIジョブ、またはサービスがHubにHTTPSリクエストを送ったときにオートメーションを起動します。次の2つのモードから選びます。

| モード | 必要なスコープ | ボディ | オフラインのWorker |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | 空だけ | `503`を返す |
| **Sealed Mailbox** | `automation:deposit` | エンドツーエンドで暗号化されたペイロード | Hub上で最大24時間キューに保持 |

{{< screenshot src="automation-webhook" alt="オートメーションのフォーム。DoorbellモードとSealed MailboxモードのWebhookイベント、エンドポイントURL、署名シークレットの操作、レート制限を表示した画面" caption="Starts onの中で、DoorbellまたはSealed MailboxのWebhookイベントを設定します。" >}}

- **Doorbell:** オンラインのWorkerを起こすための空の通知を送ります。`gh`や`git fetch`の実行など、オートメーション自身が最新の状態を読み取る場合に使ってください。
- **Sealed Mailbox:** リクエストのボディとヘッダーをWorkerの公開鍵で暗号化してからHubに送ります。そのため、Hubには暗号文だけが保存され、Workerがオフラインの間はイベントがキューに保持されます。各Workerのメールボックスは、未処理のイベントを最大256件、または最大16 MiB保持できます。
- **署名シークレット:** 各**Sealed Mailbox** Webhookイベントでは、Worker上でHMAC-SHA256署名を検証できます（Doorbellイベントの本文は空であり、署名シークレットは使用しません）。Workerは、このシークレットをオートメーションのYAMLとは別の場所に保存します。管理はフォームで行うか、`leapmux automation webhook secret set`、`rotate`、`clear`で行ってください。
- **レート制限と重複排除:** イベントに**Max runs per hour**を設定し、再試行による重複実行を防ぐため送信元の配信IDヘッダーを送信してください。最近の配信履歴は、`leapmux automation webhook deliveries <automation>`で確認できます。
- **スクリプトまたはリレーから起動する:** Doorbellの場合は`leapmux automation fire`を、ペイロードを暗号化して預ける場合は`leapmux automation fire --seal`を実行してください。外部のWebhook送信元のそばで`leapmux automation relay`を実行すると、生の本文と署名ヘッダーをWorkerのピン留め済み公開鍵で暗号化し、Worker側で検証できるようにHubのメールボックスへ転送します。Workerがオンラインの間に一度そのWorkerへ接続しておくと、CLIがWorkerの公開鍵をピン留めします。その後は、Workerがオフラインのときでもイベントを暗号化できます。

## QuietとTell Meを選ぶ {#choose-quiet-or-tell-me}

**Run Options**の**When a run ends**では、実行が問題なく終了したときの動作を設定します。

- **Quiet**（デフォルト）: 終了した実行は「[対応が必要なタブ](/docs/workspace/attention/)」に表示されず、ターン終了音も鳴りません。エージェントは`leapmux notify`で通知を送ることはできます。
- **Tell Me**: 終了した実行が**Tabs That Need You**に表示され、ターン終了音が鳴ります。

どちらのモードでも、質問、承認リクエスト、失敗、制限時間に達した実行は通知されます。詳しくは、「[実行、クリーンアップ、エージェントによる変更](/docs/automations/runs/#notifications-and-attention)」を参照してください。

## コマンドラインから作成してテストする {#create-and-test-from-the-command-line}

ターミナルでコマンドを実行するには、`agent`と`instruction`の代わりに`terminal`セクションを使います。この例では平日に毎日`git status`を実行します。`/src/api`をリポジトリのフォルダーに置き換えてください。

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

この例を`ci-watch.yaml`として保存します。オートメーションを作成して実行します。

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

ファイルにチェックや**Only if**の条件がある場合は、`leapmux automation test --file ci-watch.yaml`でオートメーションを実行せずにチェックや条件をテストできます。

既存のオートメーションを同じファイルから更新するには`leapmux automation apply ci-watch.yaml`を、既存のオートメーションをYAMLに書き出すには`leapmux automation export <automation>`を使用してください。[`leapmux-automations`スキル](/docs/cli/agent-skills/)を使えるエージェントに、オートメーションの作成、テスト、保存を任せることもできます。

すべてのコマンドとフラグについては、[オートメーションのコマンド](/docs/reference/commands/automations/)を参照してください。

## 関連ページ {#related}

- [チェックと条件](/docs/automations/checks/): 終了コード、シェル、出力の上限、検証済みの使用例を確認します。
- [実行、クリーンアップ、エージェントによる変更](/docs/automations/runs/): 実行のライフサイクル、worktreeのクリーンアップ、エージェントによる変更の復元方法を説明します。
- [共有メモリとロール](/docs/workspace/shared-memory/#tidy-up-regularly): 共有メモリを定期的に整理するオートメーションを作成します。
