---
title: "共有メモリとロール"
description: "すべてのプロバイダーのエージェントで、1つの共有メモリを使う方法を説明します。情報の保存、エージェントによる変更のレビュー、ロールの割り当て、既存のメモのインポートを取り上げます。"
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

共有メモリは、プロバイダーを問わず、LeapMuxのすべてのエージェントが読み取る情報と指示をまとめたものです。このページでは、共有メモリをオンにする方法、エントリーの扱い方、LeapMuxが共有メモリを保存する場所を説明します。

**エントリー**は、「テスト用データベースにはポート5433が必要」といった1件の情報です。ほとんどのエントリーはエージェントが保存しますが、自分で追加することもできます。**指示**は、「mainには絶対にプッシュしない」といった、ユーザーが承認するか自分で書くルールです。

## 共有メモリをオンにする {#turn-the-shared-memory-on}

新しいアカウントでは、共有メモリはオフになっています。

1. **Preferences → Memory**を開きます。
2. **Shared memory**をオンにします。

オンにすると何が変わるかは、スイッチの説明に書かれています。

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days.（LeapMuxが起動するエージェントは、1つのメモリを共有します。オンの間、LeapMuxでは、Claude Code、Codex、Muse Codeは独自のメモリを使わずに起動します。LeapMuxの外では何も変わりません。すでに動作しているエージェントでは、独自のメモリの扱いは次回の起動時に変わります。エージェントによる影響の大きい変更は確認が必要なタブに表示され、どの変更も30日間復元できます。）

ほかのエージェントの設定は変わりません。たとえば、Grok BuildやOh My Piのメモリをオンにしている場合は、LeapMuxでもオンのままです。

後で共有メモリをオフにしても、エントリーは残ります。

{{< screenshot src="memory-preferences" alt="Shared memoryスイッチ、インポート、共有メモリを保存しているマシンの一覧があるMemoryセクション" caption="Preferences → Memoryです。" >}}

## エントリーを確認・変更する {#read-and-change-the-entries}

**Workspaces**の横にある\ **`⋯`**\ メニューを開き、**Memory…**\ を選択してください。[コマンドパレット](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)で**Open Memory**を選択することもできます。

{{< screenshot src="memory" alt="左側に適用範囲の一覧、右側に1つのリポジトリの指示とエントリーを表示した共有メモリの画面" caption="1つのリポジトリのエントリーです。" >}}

LeapMuxは**Memory**をタブで開きます。チャットやファイルと並べて表示すると、指示と作業内容を照らし合わせられます。このタブでは、エントリーの履歴を読んだり、ロールを編集したり、インポート内容を確認したりできます。同じ共有メモリの異なるエントリーをワークスペースごとに表示できます。タブを開けない場合は、LeapMuxがダイアログを開きます。

左側の一覧には、適用範囲が表示されます。**適用範囲**は、エントリーがどのエージェントに渡されるかを決めます。

| 適用範囲 | エントリーを受け取るエージェント |
| --- | --- |
| **You** | すべてのマシンのすべてのエージェント |
| リポジトリ | このリポジトリで作業するすべてのエージェント（自分のすべてのマシンが対象） |
| ワークスペース | このワークスペースのすべてのエージェント |
| ロール | この[ロール](#give-an-agent-a-role)を持つすべてのエージェント |

2つのエントリーの内容が矛盾する場合、LeapMuxは、より限定された適用範囲のエントリーに従うように、エージェントに伝えます。優先順位は、ワークスペース、ロール、リポジトリ、**You**の順です。**Confirmed**と表示されていないエントリーよりも、`AGENTS.md`が優先されます。

適用範囲は、エントリーを整理するためのものです。エージェントのアクセスを制限するものではないため、コマンドを実行できるエージェントは、別のリポジトリのエントリーも読み取ったり、変更したりできます。どの変更も、{{< duration account-store-retention >}}間は取り消せます。

- **Add Entry**は、表示中の適用範囲にエントリーを追加します。
- **Edit**は、エントリーを変更します。変更すると、ユーザーがその内容を承認したことを示す**Confirmed**が表示されます。入力欄の使い方はチャットのコンポーザーと同じですが、ここでは`Enter`を押すと常に改行されます。保存するには、`⌘Enter` / `Ctrl+Enter`を押してください。
- **Move To**は、エントリーを別の適用範囲に移動します。まとめて移動するには、複数のエントリーを選択してください。
- **Undo**は、**New**と表示されたエントリーの最後の変更を取り消します。この変更は、ユーザーが最後に共有メモリを表示した後で、エージェントが行ったものです。
- **History…**\ は、以前のバージョンと、それぞれを誰が書いたかを表示します。
- **Deleted**は一覧の最後にあり、復元できるエントリーが入っています。

LeapMuxは、削除したエントリーと以前のバージョンを{{< duration account-store-retention >}}間保持します。1つの適用範囲に保存できるエントリーは最大500件、1つのエントリーのテキストは最大4,096バイトです。

長いエントリーは、ほかのエージェントにタイトルと最初の文しか渡されないことが多いため、伝えたい情報はその両方に書いてください。エントリーの内容が最後に書かれた、または確認された日付も渡されます。エージェントがブランチで書いたエントリーでは、そのブランチがマージされるまで、ブランチ名も渡されます。インポートしたメモには、元のプログラムがメモを書いた日付が残ります。

動作中のエージェントには、次の入力と一緒に変更が渡されます。エージェントに現在渡されている内容は、[**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session)の**Memory**の行で確認できます。

## エージェントによる変更をレビューする {#review-what-agents-change}

エージェントによる共有メモリ、ロール、指示、共有メモリの設定、起動時のデフォルトへの変更はすぐに適用され、以前のバージョンは{{< duration account-store-retention >}}間復元できます。LeapMuxは、パスワード、トークン、鍵が含まれていると認識したテキストを常に拒否し、画面に表示されない文字を取り除くので、ユーザーとエージェントが読むテキストは同じになります。

**Repository**または**Workspace**の適用範囲にある通常の未確認エントリーには、**Memory…**\ 内に**New**マークとワンクリックの**Undo**ボタンが表示されます。影響の大きい変更では、「[対応が必要なタブ](/docs/workspace/attention/)」にレビューカードが表示されます。

- **ロール、指示、共有メモリの設定、起動時のデフォルト:** 共有メモリがオフの間でも、エージェントによるすべての作成・編集・削除でカードが表示されます。
- **影響の大きいエントリー:** **You**のエントリー、**Role**のエントリー、**Confirmed**のエントリーに対するエージェントのすべての変更、**You**や**Role**への移動、削除済みブランチの整理による削除や移動、すでに表示中のカードがあるエントリーへの追加の変更です。

{{< screenshot src="memory-question" alt="Tabs That Need Youに表示されたNew Entry: Token rotationのレビューカード。Review…、Snooze、Dismiss、Deleteの各ボタンを示す画面" caption="エージェントによる影響の大きい変更では、Tabs That Need Youにレビューカードが表示されます。" >}}

「[対応が必要なタブ](/docs/workspace/attention/)」の各カードでは、エージェントの作業を中断せずに次の操作ができます。

- **Review…**\ は、現在の状態、バージョン1からの累計の変更内容、およびそれぞれに**Restore**ボタンが付いたすべての以前のバージョンを表示するダイアログを開きます。**Show Source**をクリックすると、指示のMarkdownソースを確認できます。**Acknowledge**をクリックすると、現在の状態を維持したままカードが消えます。
- **Restore**（以前のバージョンが複数ある場合は**Restore…**\ ）は、対象を以前のバージョンに戻します。**Deleted Role**を復元すると、ロールと、そのロールと一緒に削除されたすべてのエントリーの両方が復元されます（すでに復元したエントリーや別の場所へ移動したエントリーは除きます）。
- **Delete**は、新しく作成されたエントリーまたはロールを削除します。新しいロールにすでにエントリーや追加の編集がある場合、意図せず内容が失われないよう、**Delete**は先にレビューダイアログを開きます。
- **Snooze**は、カードを30分間、2時間、または明日の9:00まで隠します。**×**（Dismiss）は、現在の状態を維持したままカードを閉じます。カードを閉じたりスヌーズしたりする操作、リポジトリの関連付け、メモのインポートを行えるのはユーザーだけです。

{{< screenshot src="role-approval-dialog" alt="変更されたReviewerロールのレビューダイアログ。Bypassの警告、現在のロール項目、Changes since version 1、バージョンごとのRestoreボタン付きのEarlier versions、Acknowledgeが表示された画面" caption="変更されたロールをReview…で開くと、Bypassの警告、累計の差分、バージョンごとのRestoreが表示されます。" >}}

コマンドラインでは、`leapmux memory notices`でアクティブなレビューカードを一覧表示し、`leapmux memory notices <notice>`で差分と以前のバージョンを確認できます。以前のバージョンを復元するには`leapmux memory revert <notice>`または`leapmux role restore <role>`を、復元できる削除済みロールを確認するには`leapmux role list --deleted`を、カードを閉じたりスヌーズしたりするには`leapmux memory dismiss <notice>`または`leapmux memory snooze <notice>`を実行してください。

## エージェントにロールを割り当てる {#give-an-agent-a-role}

ロールは、「Reviewer」（レビュー担当）のような、エージェントに任せる役割です。一度定義すれば、繰り返し使えます。ロールには、指示、任意の**When to use it**の説明、および**Starts with**の下に並ぶ順序付きのエージェント一覧を持たせます。ロールの指示とエントリーは、そのロールを持つすべてのエージェントに渡されます。

1. 共有メモリを開き、左側の一覧で**New Role…**\ を選択します。
2. **Name**、任意の**When to use it**の説明、**Instructions**を入力します。
3. **Starts with**の下で、プログラム、モデル、推論強度、権限を選択します。各項目を**Not set**のままにすると、ランチャーは設定済みの[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)またはランチャーで最後に選択した値を使用します。
4. ランチャーで、メッセージ入力欄の上にある**No Role**をクリックし、ロールを選択します。

{{< screenshot src="role-dialog" alt="Name、When to use it、Instructions、およびStarts withの下に並ぶエージェントを表示したEdit Roleフォーム" caption="Edit Roleフォームです。名前、使う場面、指示、およびStarts withの下に並ぶ順序付きのエージェント一覧を設定します。" >}}

ロールで指定した内容が、ランチャーに反映されます。動作中のエージェントに別のロールを割り当てるには、エージェントのタブを右クリックし、**Role**を選択してください。エージェントは、次の入力と一緒に新しい指示を受け取りますが、プログラムとモデルは変わりません。

ロールは、共有メモリがオフの間も使えます。その場合、エージェントに渡されるのは指示だけで、エントリーは渡されません。共有メモリがオフの間でも、どのエージェントもコマンドですべてのロールとその指示を読み取れるほか、ロール、指示、共有メモリの設定、または起動時のデフォルトを変更できます。それぞれの変更について、「[対応が必要なタブ](/docs/workspace/attention/)」にレビューカードが表示されます。

ほかのエージェントに影響されない意見が必要な場合は、新しいエージェントを[ワークスペースのエントリーを渡さずに起動する](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)こともできます。

### 1つのロールに複数のエージェントを設定する {#give-a-role-several-agents}

1つのロールの**Starts with**の下には、優先順位順に最大10個のエージェントを登録できます。

- 行を追加するには**Add Agent**をクリックし、順序を変更するにはドラッグハンドル、または\ **`⋯`**\ メニューの**Move Up**や**Move Down**を使用してください。
- 行の\ **`⋯`**\ メニューを開くと、**More Agent Options**を設定したり、実行できる**Machines**を制限したり（完全一致の名前、または`*`や`?`を使ったパターン）、**Systems**をmacOS、Linux、Windowsに制限したりできます。
- このロールを使ってエージェントを1つ起動すると、LeapMuxは一覧の中でそのマシンにインストールされていて許可されている最初のエージェントを選びます。ランチャーでロール内の別のエージェントを選ぶには、ロールメニューを開き、**Agents of** `<role>`の下にある項目を選択してください。
- アカウントのロールでは、ロール内のすべてのエージェントが同じ1台のマシンだけを完全一致で許可している場合、ランチャーはそのマシンを自動的に選択します。リポジトリのロールは、選択されているマシンを変更しません。
- [`/leapmux-review`や`/leapmux-council`](/docs/cli/agent-skills/)などのAgent Skillsは、**When to use it**を読み取り、同じロール内の利用可能な複数のエージェントを順番に起動できます。

### リポジトリでロールを共有する {#share-roles-in-a-repository}

チームでロールを共有するには、Gitチェックアウトのルートに`.leapmux/conf/roles.yaml`を配置します。

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **対象となるフォルダー:** LeapMuxは、新しいworktreeやブランチを作成する前に、エージェントの作業フォルダーから`.leapmux/conf/roles.yaml`を読み取ります。Gitリポジトリ外のフォルダーとスクラッチフォルダーには、リポジトリのロールはありません。
- **両方に同じ名前のロールがある場合:** 大文字と小文字を区別せずに同じ名前のロールが自分のアカウントにもある場合、名前でロールを指定するとアカウントのロールが優先されます。一覧には両方が表示され、完全なIDである`id:repository:<name>`を指定するとリポジトリのロールを選択できます。
- **専用の共有メモリはない:** リポジトリのロールには、ロール適用範囲の共有メモリがありません。プロジェクトに関する情報は、代わりに`--level repository`で保存してください。
- **変更は新しいエージェントに適用される:** 動作中のエージェントは、起動時の指示を維持します。`.leapmux/conf/roles.yaml`を編集すると、新しく起動するエージェントと、ロールを割り当て直したエージェントに適用されます。
- **ファイルの制限とエラー:** ファイルは、最大256 KBの通常ファイルである必要があります。構文エラーまたはスキーマエラーがある場合は該当行が表示され、アカウントのロールが非表示になることはありません。

リポジトリのロールでは、追加の確認なしで**Bypass permissions**を設定できます。信頼できないリポジトリのロールを使う前に、「[自分で作成していないコンテンツ](/docs/security/trust-model/#content-that-you-did-not-write)」を参照してください。

## 既存のメモをインポートする {#import-the-notes-that-you-have}

多くのエージェントのプログラムは、独自のメモを保存しています。ほかのエージェントがそのメモを読めるのは、メモをインポートした後だけです。

1. **Memory**または**Preferences → Memory**で、**Import Memories…**\ をクリックします。
2. マシンとプログラムを選択します。
3. メモを選択し、それぞれの適用範囲を選択して、**Import**をクリックします。

LeapMuxが、プログラムのファイルを変更または削除することはありません。もう一度インポートするときは、以前にインポートしたメモをLeapMuxが認識します。

| プログラム | メモの保存場所 |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/`と`~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`と、リポジトリの`.agents/memory/` |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `memories`フォルダーの`learned.md` |
| Command Code | `~/.commandcode/taste/`と、リポジトリの`.commandcode/taste/` |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

GitHub Copilotのメモはインポートできません。このプログラムは、メモをGitHubに保存するためです。

## 定期的に整理する {#tidy-up-regularly}

共有メモリが増えてきたら、エントリーの見直し、重複の統合、リポジトリと照合して古くなった事実の確認、古くなったエントリーへのフラグ付けを行うオートメーションを設定できます。

1. 共有メモリを開きます（**Workspaces**の横の\ **`⋯`** → **Memory…**）。
2. **Memory**のサイドバーで**Tidy Up Regularly…**\ をクリックします。整理用のスケジュール、指示、権限があらかじめ入力された状態で**New Automation**フォームが開きます。
3. マシン、エージェント、スケジュールを選択し、**Create Automation**をクリックします。

コマンドラインからオートメーションを作成するには、`leapmux memory tidy`（プレビューには`--dry-run`）を実行してください。

共有メモリを整理するオートメーションの仕組みは次のとおりです。

- **十分な変化があるときだけ実行される:** スケジュールされた実行の前に、LeapMuxは前回の整理以降に10件以上のエントリーが変更されたかを確認します。変更されたエントリーが10件未満の場合は、実行は開始されません。
- **レビューカードが表示される変更:** 整理エージェントは未確認のエントリーを直接編集または削除します。確認済みのエントリー、ユーザー適用範囲のエントリー、ロール適用範囲のエントリー、または削除済みブランチのエントリーに対する変更はすぐに適用され、「[対応が必要なタブ](/docs/workspace/attention/)」にレビューカードが表示されるため、{{< duration account-store-retention >}}間は確認や復元ができます。
- **コスト:** 各実行は、ユーザーのサブスクリプションまたはAPIキーを使ってコーディングエージェントのセッションを開始し、事実を確認するために各リポジトリを読み取ります。
- **リポジトリをまたいだ参照:** 1つの整理エージェントはそのマシン上のすべてのリポジトリの共有メモリを参照できるため、あるリポジトリの情報を別のリポジトリに移すことがあります。
- **一時停止または手動実行:** サイドバーでオートメーションのワークスペースの\ **`⋯`**\ メニューを開いて**Pause**または**Run Now**を選択するか、コマンドラインから`leapmux automation pause <automation>`または`leapmux automation run <automation>`を実行してください。

## エントリーをAGENTS.mdに書き込む {#write-entries-into-agentsmd}

チームのメンバーや、LeapMuxの外のエージェントにも必要な情報は、`AGENTS.md`に移してください。

1. 共有メモリでリポジトリを開き、**Incorporate into AGENTS.md…**\ をクリックします。このタスクが入力され、新しいworktreeが選択された状態で、ランチャーが開きます。
2. エージェントを選択し、**Send**をクリックします。エージェントは、内容が現在も正しいエントリーを、専用のブランチでファイルに書き込みます。
3. ブランチをレビューし、マージします。

デフォルトブランチにエントリーの内容が入ると、LeapMuxはそのエントリーを削除します。ユーザーではなくエージェントがこのタスクを開始した場合、LeapMuxは、**Confirmed**と表示されたエントリーごとに、先にユーザーに確認を求めます。削除されたエントリーは、その後も{{< duration account-store-retention >}}間、**Deleted**で確認できます。

## 共有メモリとタイトルの保存場所 {#where-leapmux-keeps-the-memory-and-the-titles}

共有メモリ全体と、すべてのワークスペースのタイトルは、自分の各マシンにあるWorkerの`worker.db`ファイルに、読み取り可能なテキストとして保存されます。Hubは、1台のマシンで行った変更をほかのマシンに受け渡すだけで、その内容を読み取れません。これによって何が保護されるかについては、「[信頼モデル](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)」を参照してください。

- **1台以上のマシンがオンラインである必要があります。** すべてのマシンがオフラインの場合、アプリには最後に取得したタイトルとエントリーが表示され、変更はできません。
- **新しいマシン**は、オンラインになっている別のマシンからコピーを受け取ります。それまでに保存できるのは、新しいエントリーと新しいワークスペースのタイトルだけです。ほかのマシンがもうない場合は、LeapMuxから[削除](/docs/machines/workers/#remove-a-machine)してください。その後、新しいマシンは、すでに保存している内容だけで動作を続けます。
- **オフラインだったマシン**は、オンラインに戻ると変更を受け取ります。{{< duration account-store-retention >}}を超えてオフラインだった場合は、完全なコピーを受け取ります。
- **削除したマシン**では、ディスクにコピーが残りますが、それ以降の変更は届きません。それが唯一のマシンだった場合は、[同じマシンをもう一度登録](/docs/self-hosting/managing-workers/#remove-a-worker)しない限り、共有メモリとタイトルが失われます。

**Preferences → Memory → Where LeapMux keeps it**では、マシンの一覧と、最新の状態になっているマシンを確認できます。

### バックアップを取る {#keep-a-backup}

2台目のマシンがあれば、すべての内容のバックアップになります。マシンが1台だけの場合は、次のいずれかを定期的に行ってください。

- **共有メモリをファイルに保存する:** いずれかの適用範囲の\ **`⋯`**\ メニューで、**Export All…**\ を選択してください。ファイルには、エントリー、指示、ロール、関連付けたリポジトリが含まれます。以前のバージョン、削除したエントリー、タイトルは含まれません。ファイルを読み込むには、**Import Memories…**\ をクリックし、プログラムの一覧で**Exported File…**\ を選択してください。
- **[Workerをバックアップする](/docs/self-hosting/upgrade-backup-remove/):** ワークスペースのタイトルも含まれるのは、`worker.db`のコピーだけです。

## エージェントごとの制限 {#limits-of-single-agents}

- **Command Code**には共有メモリが渡されますが、エントリーを保存できるのは**Bypass permissions**の場合だけです。もう一方のモードでは、許可が必要なコマンドをすべて拒否します。
- **CodexとMuse Code**では、サンドボックスのネットワークがオフの間、`leapmux`をサンドボックスの外で実行する必要があるため、エージェントがその許可を求めます。Windowsマシンを除き、[単純な`leapmux memory`コマンドはLeapMux自体が許可します](/docs/agents/permissions/#answer-an-approval-prompt)。それ以外の承認リクエストは、すべてユーザーに表示されます。
- **プログラムのサブエージェント**には、Codex、Antigravity CLI、DeepSeek Harnessを除き、共有メモリは自動的には渡されません。サブエージェントは、`leapmux memory list`で共有メモリを読み取れます。

## コマンドラインを使う {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

すべてのコマンドは、「[共有メモリとロールのコマンド](/docs/reference/commands/memory/)」で確認できます。

## 問題が起きた場合 {#if-something-goes-wrong}

### 2つのリポジトリでエントリーを共有したい {#two-repositories-should-share-their-entries}

LeapMuxは、リモートによってリポジトリを識別します。チェックアウトのリモートを変更すると、LeapMuxは、エントリーを維持するかどうかを確認します。フォークやミラーの場合は、リポジトリの\ **`⋯`**\ メニューで**Same Repository As…**\ を選択してください。すると、どちらのリポジトリのエージェントも、両方のリポジトリのエントリーを読み取ります。

### エントリーに「Not sent yet」と表示される {#an-entry-shows-not-sent-yet}

このマシンは、Hubに接続できていないか、別のマシンから共有メモリのコピーをまだ受け取っていません。そのため、エントリーは、ほかのマシンにもエージェントにもまだ届いていません。接続が回復するか、コピーが届くと、LeapMuxがエントリーを送信します。

## 関連ページ {#related}

- [対応が必要なタブ](/docs/workspace/attention/): エージェントによる変更をレビューし、質問に応答します。
- [エージェントを起動する](/docs/agents/start-an-agent/): プログラム、モデル、ロールを選択します。
- [ワークスペースをアーカイブまたは削除する](/docs/workspace/archive-and-delete/): ワークスペースのエントリーをどう扱うかを決めます。
