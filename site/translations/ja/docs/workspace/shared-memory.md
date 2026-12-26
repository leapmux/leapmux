---
title: "共有メモリとロール"
description: "すべてのプロバイダーのエージェントで、1つの共有メモリを使う方法を説明します。情報の保存、エージェントに許可する変更、ロールの割り当て、既存のメモのインポートを取り上げます。"
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

共有メモリは、プロバイダーを問わず、LeapMuxのすべてのエージェントが読み取る情報と指示をまとめたものです。このページでは、共有メモリをオンにする方法、エントリーの扱い方、LeapMuxが共有メモリを保存する場所を説明します。

**エントリー**は、「テスト用データベースにはポート5433が必要」といった1件の情報です。ほとんどのエントリーはエージェントが保存しますが、自分で追加することもできます。**指示**は、「mainには絶対にプッシュしない」といった、ユーザーだけが書くルールです。

## 共有メモリをオンにする {#turn-the-shared-memory-on}

新しいアカウントでは、共有メモリはオフになっています。

1. **Preferences → Memory**を開きます。
2. **Shared memory**をオンにします。

オンにすると何が変わるかは、スイッチの説明に書かれています。

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start.（LeapMuxが起動するエージェントは、1つのメモリを共有します。オンの間、LeapMuxでは、Claude Code、Codex、GitHub Copilot、Muse Codeは独自のメモリを使わずに起動します。LeapMuxの外では何も変わりません。すでに動作しているエージェントでは、独自のメモリの扱いは次回の起動時に変わります。）

ほかのエージェントの設定は変わりません。たとえば、Grok BuildやOh My Piのメモリをオンにしている場合は、LeapMuxでもオンのままです。

後で共有メモリをオフにしても、エントリーは残ります。

{{< screenshot src="memory-preferences" alt="Shared memoryスイッチ、SmartとBypassの選択、インポート、共有メモリを保存しているマシンの一覧があるMemoryセクション" caption="Preferences → Memoryです。" >}}

## エントリーを確認・変更する {#read-and-change-the-entries}

**Workspaces**の横にある\ **`⋯`**\ メニューを開き、**Memory…**\ を選択してください。[コマンドパレット](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)で**Open Memory**を選択することもできます。

{{< screenshot src="memory" alt="左側に適用範囲の一覧、右側に1つのリポジトリの指示とエントリーを表示した共有メモリの画面" caption="1つのリポジトリのエントリーです。" >}}

左側の一覧には、適用範囲が表示されます。**適用範囲**は、エントリーがどのエージェントに渡されるかを決めます。

| 適用範囲 | エントリーを受け取るエージェント |
| --- | --- |
| **You** | すべてのマシンのすべてのエージェント |
| リポジトリ | このリポジトリで作業するすべてのエージェント（自分のすべてのマシンが対象） |
| ワークスペース | このワークスペースのすべてのエージェント |
| ロール | この[ロール](#give-an-agent-a-role)を持つすべてのエージェント |

2つのエントリーの内容が矛盾する場合、LeapMuxは、より限定された適用範囲のエントリーに従うように、エージェントに伝えます。優先順位は、ワークスペース、ロール、リポジトリ、**You**の順です。**Confirmed**と表示されていないエントリーよりも、`AGENTS.md`が優先されます。

- **Add Entry**は、表示中の適用範囲にエントリーを追加します。
- **Edit**は、エントリーを変更します。変更すると、ユーザーがその内容を承認したことを示す**Confirmed**が表示されます。入力欄の使い方はチャットのコンポーザーと同じですが、ここでは`Enter`を押すと常に改行されます。保存するには、`⌘Enter` / `Ctrl+Enter`を押してください。
- **Move to**は、エントリーを別の適用範囲に移動します。まとめて移動するには、複数のエントリーを選択してください。
- **Undo**は、**New**と表示されたエントリーの最後の変更を取り消します。この変更は、ユーザーが最後に共有メモリを表示した後で、エージェントが行ったものです。
- **History…**\ は、以前のバージョンと、それぞれを誰が書いたかを表示します。
- **Deleted**は一覧の最後にあり、復元できるエントリーが入っています。

LeapMuxは、削除したエントリーと以前のバージョンを{{< duration account-store-retention >}}間保持します。1つの適用範囲に保存できるエントリーは最大500件、1つのエントリーのテキストは最大4,096バイトです。

動作中のエージェントには、次の入力と一緒に変更が渡されます。エージェントに現在渡されている内容は、[**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session)の**Memory**の行で確認できます。

## エージェントに許可する変更を決める {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory**には、2つのモードがあります。

- **Smart**は、デフォルトのモードです。エージェントは、リポジトリまたはワークスペースに関する情報を、確認なしで保存します。エントリーがすべてのエージェントまたは特定のロールに渡されるようになる前と、承認済みのエントリーを変更する前には、ユーザーに確認を求めます。
- **Bypass**では、エージェントが確認なしでエントリーを保存、変更、削除できます。

どちらのモードでも、エージェントが実行できる操作は変わりません。実行できる操作については、「[権限と承認](/docs/agents/permissions/)」を参照してください。また、どちらのモードでも、LeapMuxは、パスワード、トークン、鍵が含まれていると認識したテキストを拒否します。エージェントは、指示、ロール、これらの設定を一切変更できません。

{{< screenshot src="memory-question" alt="エントリーを追加してよいかを尋ねるエージェントの質問。DenyボタンとAllowボタン、Allowの横のメニューがある画面" caption="すべてのエージェントに渡されるエントリーを追加する前に、エージェントが確認を求めます。" >}}

質問は、[対応が必要なタブの一覧](/docs/workspace/attention/)に表示されます。エージェントは応答を待たずに作業を続け、次の入力と一緒に応答を受け取ります。

- **Allow**は、エントリーを保存し、承認済みにします。
- **Allow for This Workspace Only**は、**Allow**の横のメニューにあり、テキストをこのワークスペースのエントリーとして保存します。エージェントが既存のエントリーを変更しようとしていた場合、ほかのワークスペースのすべてのエージェントには、元のエントリーがそのまま渡されます。元のエントリーが残ることを知らせるメッセージが表示され、そのメッセージの**Undo**ボタンで新しいエントリーを削除できます。
- **Edit Before Allowing…**\ も同じメニューにあり、許可する前にテキストを変更できます。エントリーを別の適用範囲に保存する場合は、メニューの代わりに`leapmux memory approve <change> --level <level>`で応答してください。応答を待っている変更は、`leapmux memory requests`で一覧表示できます。
- **Deny**は、何も保存しません。理由をエージェントに伝えるには、質問自体をクリックし、ダイアログに理由を入力してください。

## エージェントにロールを割り当てる {#give-an-agent-a-role}

ロールは、「Reviewer」（レビュー担当）のような、エージェントに任せる役割です。一度定義すれば、繰り返し使えます。新しいエージェントのプログラム、モデル、推論強度、権限も、ロールで指定できます。ロールの指示とエントリーは、そのロールを持つすべてのエージェントに渡されます。

1. 共有メモリを開き、左側の一覧で**New Role…**\ を選択します。
2. 名前と指示を入力します。**Starts with**の下の各項目は、**Not set**のままでもかまいません。その場合、ランチャーで最後に選択した値が使われます。
3. ランチャーで、メッセージ入力欄の上にある**No Role**をクリックし、ロールを選択します。

ロールで指定した内容が、ランチャーに反映されます。動作中のエージェントに別のロールを割り当てるには、エージェントのタブを右クリックし、**Role**を選択してください。エージェントは、次の入力と一緒に新しい指示を受け取りますが、プログラムとモデルは変わりません。

ロールは、共有メモリがオフの間も使えます。その場合、エージェントに渡されるのは指示だけで、エントリーは渡されません。共有メモリがオフの間でも、どのエージェントもすべてのロールとその指示をコマンドで読み取れますが、共有メモリのほかの内容は読み取れません。

ほかのエージェントに影響されない意見が必要な場合は、新しいエージェントを[ワークスペースのエントリーを渡さずに起動する](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)こともできます。

## 既存のメモをインポートする {#import-the-notes-that-you-have}

多くのエージェントのプログラムは、独自のメモを保存しています。ほかのエージェントがそのメモを読めるのは、メモをインポートした後だけです。

1. **Preferences → Memory**を開き、**Import Their Memories…**\ をクリックします。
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

## エントリーをAGENTS.mdに書き込む {#write-entries-into-agentsmd}

チームのメンバーや、LeapMuxの外のエージェントにも必要な情報は、`AGENTS.md`に移してください。

1. 共有メモリでリポジトリを開き、**Incorporate into AGENTS.md…**\ をクリックします。このタスクが入力され、新しいworktreeが選択された状態で、ランチャーが開きます。
2. エージェントを選択し、**Send**をクリックします。エージェントは、内容が現在も正しいエントリーを、専用のブランチでファイルに書き込みます。
3. ブランチをレビューし、マージします。

デフォルトブランチにエントリーの内容が入ると、LeapMuxはそのエントリーを削除します。ユーザーではなくエージェントがこのタスクを開始した場合、LeapMuxは、**Bypass**モードを除き、**Confirmed**と表示されたエントリーごとに、先にユーザーに確認を求めます。削除されたエントリーは、その後も{{< duration account-store-retention >}}間、**Deleted**で確認できます。

## 共有メモリとタイトルの保存場所 {#where-leapmux-keeps-the-memory-and-the-titles}

共有メモリ全体と、すべてのワークスペースのタイトルは、自分の各マシンにあるWorkerの`worker.db`ファイルに、読み取り可能なテキストとして保存されます。Hubは、1台のマシンで行った変更をほかのマシンに受け渡すだけで、その内容を読み取れません。これによって何が保護されるかについては、「[信頼モデル](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)」を参照してください。

- **1台以上のマシンがオンラインである必要があります。** すべてのマシンがオフラインの場合、アプリには最後に取得したタイトルとエントリーが表示され、変更はできません。
- **新しいマシン**は、オンラインになっている別のマシンからコピーを受け取ります。それまでに保存できるのは、新しいエントリーと新しいワークスペースのタイトルだけです。ほかのマシンがもうない場合は、LeapMuxから[削除](/docs/machines/workers/#remove-a-machine)してください。その後、新しいマシンは、すでに保存している内容だけで動作を続けます。
- **オフラインだったマシン**は、オンラインに戻ると変更を受け取ります。{{< duration account-store-retention >}}を超えてオフラインだった場合は、完全なコピーを受け取ります。
- **削除したマシン**では、ディスクにコピーが残りますが、それ以降の変更は届きません。それが唯一のマシンだった場合は、[同じマシンをもう一度登録](/docs/self-hosting/managing-workers/#remove-a-worker)しない限り、共有メモリとタイトルが失われます。

**Preferences → Memory → Where LeapMux keeps it**では、マシンの一覧と、最新の状態になっているマシンを確認できます。

### バックアップを取る {#keep-a-backup}

2台目のマシンがあれば、すべての内容のバックアップになります。マシンが1台だけの場合は、次のいずれかを定期的に行ってください。

- **共有メモリをファイルに保存する:** いずれかの適用範囲の\ **`⋯`**\ メニューで、**Export All…**\ を選択してください。ファイルには、エントリー、指示、ロール、関連付けたリポジトリが含まれます。以前のバージョン、削除したエントリー、タイトルは含まれません。ファイルを読み込むには、**Import Their Memories…**\ をクリックし、プログラムの一覧で**Exported File…**\ を選択してください。
- **[Workerをバックアップする](/docs/self-hosting/upgrade-backup-remove/):** ワークスペースのタイトルも含まれるのは、`worker.db`のコピーだけです。

## エージェントごとの制限 {#limits-of-single-agents}

- **Command Code**には共有メモリが渡されますが、エントリーを保存できるのは**Bypass permissions**の場合だけです。もう一方のモードでは、許可が必要なコマンドをすべて拒否します。
- **CodexとMuse Code**では、サンドボックスのネットワークがオフの間、`leapmux`をサンドボックスの外で実行する必要があるため、エージェントがその許可を求めます。Windowsマシンを除き、[単純な`leapmux memory`コマンドはLeapMux自体が許可します](/docs/agents/permissions/#answer-an-approval-prompt)。それ以外の承認リクエストは、すべてユーザーに表示されます。
- **プログラムのサブエージェント**には、Codex、Antigravity CLI、DeepSeek Harnessを除き、共有メモリは自動的には渡されません。サブエージェントは、`leapmux memory list`で共有メモリを読み取れます。

## コマンドラインを使う {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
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

- [対応が必要なタブ](/docs/workspace/attention/): エージェントの質問に応答します。
- [エージェントを起動する](/docs/agents/start-an-agent/): プログラム、モデル、ロールを選択します。
- [ワークスペースをアーカイブまたは削除する](/docs/workspace/archive-and-delete/): ワークスペースのエントリーをどう扱うかを決めます。
