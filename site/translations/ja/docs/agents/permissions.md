---
title: "権限と承認"
description: "新しいエージェントが確認なしで行うこと、確認の頻度を増減する方法、承認リクエスト・質問・計画に応答する方法を説明します。"
type: docs
weight: 4
source_blob: fdcfa30831737a7543b36f27c2c316a01d7ae616
---

エージェントは、権限モードで許可されていない操作を行う前に、確認を求めます。このページでは、新しいエージェントが確認なしで行うこと、その動作を変更する方法、エージェントに応答する方法を説明します。

{{< callout type="warning" >}}
worktreeはファイルを分離しますが、サンドボックスではありません。エージェントは、ユーザーのOSアカウントで動作します。エージェントが確認を求めず、独自のサンドボックスもない場合、ユーザーが読み取り、変更、送信できるものはすべて、エージェントも読み取り、変更、送信できます。
{{< /callout >}}

## 新しいエージェントができること {#what-a-new-agent-can-do}

新しいエージェントは、別のモードを選択しない限り、次のいずれかのモードで起動します。LeapMuxが**Bypass permissions**を自動的に選択することはありません。それでも、確認なしで作業するエージェントが2つあります。Piは、確認を求めることがありません。OpenCodeは、**Permissions**を**Ask Before Changes**に設定するか、確認を求めるルールを書くまで、確認を求めません。

{{< agent-start-modes >}}

インストールされているClaude CodeまたはGitHub Copilotがこの表のモードを拒否した場合、エージェントは、より頻繁に確認を求める**Default**または**Manual**で起動します。[再開したセッション](/docs/agents/restart-and-fork/#resume-an-old-session)も、別のモードで起動することがあります。

## エージェントが確認を求める頻度を選ぶ {#choose-how-much-the-agent-asks}

モードの名前は、エージェントごとに異なります。LeapMuxは、該当するモードがあるすべてのエージェントに、共通の名前を持つ2つのショートカットを追加します。**Smart permissions**と**Bypass permissions**です。

| 選択肢 | 確認なしで実行されるもの | 適している場合 |
| --- | --- | --- |
| **Default**や**Manual**など、確認を求めるモード | エージェントのルールが許可するもの | リスクのある操作を1つずつ確認したい場合 |
| **Smart permissions** | エージェントの安全性チェックが安全と判断したもの | 確認の回数を減らしたい場合 |
| **Bypass permissions** | すべて | コンテナーの中、または失ってもかまわないマシンで、エージェントが作業する場合 |
| Planモード | ファイルの読み取りと、計画の作成 | エージェントがファイルを変更する前に、計画を確認したい場合 |

- **Smart permissions**がないエージェントもあります。対応しているエージェントについては、[機能マトリックス](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut)を参照してください。安全性チェックは、エージェントの機能の一部です。多くの場合、チェックにはモデルが使用されるため、判断を誤ることがあり、トークンを消費することもあります。
- **Bypass permissions**は、Piを除くすべてのエージェントで使用できます。一部のエージェントは、このモードでも独自の拒否ルールを適用します。
- Planモードは、Muse CodeとOh My Piでは使用できません。Antigravity CLIのPlanモードは、ファイルの変更をブロックしません。

{{< callout type="warning" >}}
**Bypass permissions**は、解除するまで有効です。その間、エージェントは確認なしでファイルを削除したり、あらゆるコマンドを実行したりできます。
{{< /callout >}}

### モードを変更する {#change-the-mode}

- **起動前:** launcherのメッセージ入力欄の下で、モードを選択してください。モードが表示されない場合は、**More Agent Options**（**…**）を開いてください。このメニューには、**Smart permissions**と**Bypass permissions**もあります。
- **セッション中:** composerの下にあるステータスバーでモードを選択するか、**+**\ メニューを開いてください。
- **Planモード:** ほかのモードと同じように選択するか、composerで`Shift+Tab`を押してください。このキーは、Qoder CLI、Hermes、Piでは機能しません。Hermesでは、`/plan`とタスクを入力してください。Piの`/plan`コマンドには、[拡張機能](/agents/pi/)が必要です。

一部のエージェントでは、モードは作業の進め方だけを示し、確認を求めるタイミングは2つ目の設定で決まります。この設定は、[起動時のモードの表](#what-a-new-agent-can-do)で、Grok Buildの**Approvals**のように、モードの後に示されています。この設定は、launcherでは\ **…**\ の中に、セッション中は\ **+**\ メニューにあります。ステータスバーに表示されるのはモードだけです。そのため、このようなエージェントで**Bypass permissions**がオンになっていても、ステータスバーではわかりません。

**Bypass permissions**を解除するには、エージェントが確認を求めるタイミングを決める設定を変更してください。ほとんどのエージェントでは、モードがこの設定です。2つ目の設定があるエージェントでは、モードを変更するだけでは不十分なため、2つ目の設定を変更してください。Codexでは、**Approval Policy**に加えて、**Permissions**も変更してください。

## 承認リクエストに応答する {#answer-an-approval-prompt}

composerの上に、エージェントが実行しようとしているコマンドまたは変更とともに、**Permission required**というリクエストが表示されます。エージェントは、応答があるまで待機します。

- 操作を許可するには、**Allow**をクリックしてください。リクエストに**Once**、**Session**、またはより長い期間の選択肢がある場合は、承認の有効期間を先に選択してください。エージェントは、より長い期間の承認を、自身の設定にルールとして保存することがあります。
- 操作を拒否するには、**Deny**をクリックしてください。エージェントは、その操作を行わずに作業を続けます。
- 理由を伝えて拒否するには、composerに理由を入力し、**Send Feedback**をクリックしてください。
- 拒否する代わりにターンを停止するには、リクエストの隅にある四角い**Interrupt**ボタンをクリックしてください。

多くのリクエストでは、これらのボタンの横に、マイナス記号、**Smart**、**Bypass**が表示されます。**Smart**と**Bypass**は、承認と同時にセッションのモードを変更します。マイナス記号（**Unchanged**）は、モードを維持します。

エージェントが示す選択肢の中に、操作を拒否するものがない場合、LeapMuxは**Cancel**を表示します。このボタンは、操作を拒否し、ターンを終了します。

## 質問に回答する {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="3つの選択肢、Type a custom answerと表示されたフィールド、Stop、YOLO、Submitの各ボタンがあるエージェントの質問" caption="選択肢を選択するか、自分の回答を入力します。" >}}

選択肢を選択するか、composerに回答を入力し、**Submit**をクリックしてください。選択肢を1つだけ選ぶ質問では、入力したテキストが選択肢の代わりになります。複数の選択肢を選べる質問では、入力したテキストが選択肢と一緒にエージェントに送られます。

- **YOLO**は、未回答の各質問に「Go with the recommended option.」と回答します。
- **Stop**は、回答を拒否します。

エージェントを停止させない質問もあります。この場合、エージェントが質問したことを示す行が、composerの上に表示されます。準備ができたら、**Answer**をクリックしてください。**Skip**は、回答せずに質問を閉じます。

## 計画を承認する {#approve-a-plan}

Planモードでは、エージェントは計画を作成し、**Plan ready for review**と表示して承認を求めます。

1. チャットで計画を読みます。
2. ボタンの横で権限を選択します。この権限は、承認した後の作業に適用されます。
   - **Smart**は、エージェントが対応している場合、最初から選択されています。この場合、セッションは**Smart permissions**で続きます。
   - **Bypass**は、確認なしですべてを実行します。
   - マイナス記号（**Unchanged**）は、エージェントが計画の後に使用するモードを選択します。
     - Claude Codeは、計画を始める前のモードに戻ります。そのモードが**Bypass permissions**の場合も同じです。Planモードで起動した場合は、確認を求める**Default**に戻ります。
     - CodexとGitHub Copilotは、現在の権限を維持します。現在の権限が**Bypass permissions**の場合も同じです。
     - Qoder CLIは、確認なしでファイルを変更する**Accept Edits**を使用します。
   - Grok Build、DeepSeek Harness、Piには、この選択肢が表示されません。これらのエージェントは、現在の権限で続行します。
3. 計画だけを残した空のコンテキストで作業を始めるには、**Clear Context**をオンにします。横の数値は、現在のコンテキストの使用率を示します。
4. **Approve**をクリックします。計画を変更するには、問題点をcomposerに入力し、**Send Feedback**をクリックします。**Reject**は、理由を伝えずに計画を拒否します。どちらの場合も、エージェントはPlanモードのままです。

OpenCode、Command Code、Hermesは、計画を作成しますが、承認を求めません。OpenCodeとCommand Codeで作業を始めるには、自分でモードを変更してください。

## エージェントにパスワードやキーを渡す {#give-an-agent-a-password-or-a-key}

一部のエージェントは、シークレットを求めることがあります。たとえば、Hermesは、コマンドの実行に必要な`sudo`のパスワードを求めます。入力欄は、**Show Value**をクリックするまで値を隠します。

- ブラウザーが値を保持するのは、値を送信するか、ページを再読み込みするまでの間だけです。
- LeapMuxは、値をエージェントに1回だけ送り、保存しません。チャットには、**Secret sent**と表示されます。
- LeapMuxは、エージェントがその値をどのように扱うかを制御しません。

パスワードは、通常のメッセージとして絶対に送らないでください。チャットには、すべてのメッセージが残ります。

OpenCodeは、渡されたシークレットを保存します。保存されたシークレットを確認または削除するには、**+**\ メニューを開き、**Stored Secrets…**\ を選択してください。

## コマンドラインを使う {#use-the-command-line}

プリセットを指定してエージェントを起動するか、動作中のエージェントのプリセットを変更します。

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

エージェントにそのプリセットがない場合、`--permissions`は失敗します。`leapmux agent open`の`--prefer-permissions smart`は、この場合に、エージェントを通常のモードで起動します。`leapmux agent providers`は、各エージェントのプリセットを一覧表示します。

ターミナルまたはスクリプトから、エージェントに応答します。

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

エージェントが自分のリクエストを承認することはできません。質問とシークレットには、[`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer)を使用してください。シークレットの場合、このコマンドは、入力内容が表示されないプロンプトで入力を求めます。コマンドに直接書かれたシークレットは受け付けません。

## 問題が起きた場合 {#if-something-goes-wrong}

- **Clear Contextをオンにすると、LeapMuxが承認を送信しない:** LeapMuxがエージェントの計画を読み取れませんでした。このまま新しいコンテキストで作業を始めると、コンテキストに計画が含まれません。**Clear Context**をオフにして、もう一度計画を承認してください。
- **Smart permissionsが見つからない:** エージェントが対応していないか、アカウントまたはその管理者が許可していません。
- **エージェントの作業が進まず、リクエストも表示されない:** ほかのエージェントまたはサブエージェントが、応答を待っている可能性があります。対応が必要なタブは、サイドバーに表示されます。「[Workspaceを管理する](/docs/workspace/workspaces/)」を参照してください。
- **macOSがフォルダーへのアクセス許可を求める:** この確認は、エージェントではなくmacOSによるものです。1回の応答で済ませる方法については、「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。

## 関連ページ {#related}

- [エージェントとチャットする](/docs/agents/chat/): エージェントの停止や、ほかの設定の変更ができます。
- [Worktreeとブランチ](/docs/workspace/worktrees-and-branches/): エージェントごとに、専用のファイル一式を用意します。
- [機能マトリックス](/docs/reference/agent-feature-matrix/): 各エージェントの承認、質問、Planモードへの対応を確認します。
