---
title: "よくある質問"
description: "LeapMuxに関するよくある質問に短く答えます。費用、サブスクリプション、テレメトリ、対応するコンピューターとエージェント、worktree、スマートフォン、別のマシン、データを扱います。"
type: docs
weight: 5
source_blob: 2a92f1816cbad3f3908517138c62c29758efb96b
---

このページでは、よくある質問に短く答えます。どの回答にも、詳しい内容を説明するページへのリンクがあります。

## 費用、ライセンス、プライバシー {#cost-license-and-privacy}

### 自分のClaudeやChatGPTのサブスクリプションを使えますか？ {#does-leapmux-use-my-claude-or-chatgpt-subscription}

はい。LeapMuxは、ユーザーがインストールしてサインインしたエージェントのプログラムを実行します。そのため、サブスクリプションやAPIキーはこれまでどおり使えます。LeapMux自体にはサブスクリプションがなく、トークンの販売もしていません。必要なものは、「[エージェントを起動する](/docs/agents/start-an-agent/)」で確認できます。

### LeapMuxは無料ですか？また、ライセンスは何ですか？ {#is-leapmux-free-and-what-is-its-license}

LeapMuxは無料です。会社内の業務で使う場合も無料です。ライセンスのFSL-1.1-ALv2は、ソースアベイラブル（source-available）であり、オープンソースではありません。LeapMuxと競合する商用製品の中で、LeapMuxを他者に提供することは認められていません。各バージョンは、2年後にApache 2.0になります。ライセンスについては、「[法的情報](/docs/reference/legal/)」で説明しています。

### LeapMuxはテレメトリを送信しますか？ {#does-leapmux-send-telemetry}

いいえ。LeapMuxのソフトウェアが、使用状況レポート、分析データ、クラッシュレポートをLeapMuxプロジェクトに送信することはありません。一部の機能が他社に送信する少数のリクエストは、「[プライバシー](/privacy/)」に一覧があります。

### Hubはコードやチャットを読み取れますか？ {#can-the-hub-read-my-code-or-my-chats}

Hubは、アプリとエージェントのマシンの間でメッセージを受け渡すサーバーです。メッセージはエンドツーエンド暗号化されているため、メッセージを監視するだけのHubは、内容を読み取れません。一方、誰かに乗っ取られたHubは、ユーザーになりすまして操作できます。その理由は、「[信頼モデル](/docs/security/trust-model/)」で説明しています。

## インストールとセットアップ {#install-and-set-up}

### サーバーは必要ですか？ {#do-i-need-a-server}

いいえ。LeapMux Desktopは、すべてを1台のコンピューターで実行します。サーバーが役立つのは、複数の人でLeapMuxを使う場合か、SSHで接続できないマシンを、自分のコンピューターの電源を切っている間も使う必要がある場合です。「[構成を選ぶ](/docs/getting-started/choose-a-setup/)」を参照してください。

### どのコンピューターでLeapMuxを実行できますか？ {#which-computers-can-run-leapmux}

LeapMuxは、Appleシリコンを搭載したMac、Windows、Linuxで動作します。Intelプロセッサーを搭載したMac向けの配布ファイルはありません。対応するシステムとプロセッサーは、「[LeapMuxをインストールする](/docs/getting-started/installation/)」に一覧があります。

### デスクトップアプリとブラウザーのどちらを使うべきですか？ {#should-i-use-the-desktop-app-or-a-browser}

どちらも同じインターフェイスを表示します。デスクトップアプリを自分のコンピューターで使う場合、サインインは不要です。ブラウザーは、どのデバイスでも使えます。ほかの人がHubを運用している場合は、デスクトップアプリのほうが安全です。[そのHubから受け取ったコードを実行しない](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from)ためです。

### tmuxなどのツールとは何が違いますか？ {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux`は、各エージェントのターミナルを表示します。LeapMuxは、編集ごとの差分を含むチャットを表示し、エージェントごとに専用のGit worktreeを用意できます。「[比較](/compare/)」では6つのツールを取り上げ、それぞれのツールのほうが適している場合を示しています。

### LeapMuxではどのコーディングエージェントを使えますか？ {#which-coding-agents-work-with-leapmux}

LeapMuxには、{{< agent-provider-count >}}種類のエージェントに対応するチャット画面があります。そのほかのエージェントは、ターミナルタブで動作します。エージェントごとに使える機能は、「[エージェント機能マトリックス](/docs/reference/agent-feature-matrix/)」で確認できます。

{{< agent-logos >}}

### エージェントをインストールしてサインインするには、どうすればよいですか？ {#how-do-i-install-an-agent-and-sign-in}

エージェントを実行するマシンに、そのエージェントのプログラムをインストールしてください。ターミナルで一度起動し、そこでサインインすると、LeapMuxはそのサインイン情報を使用します。「[対応エージェント](/agents/)」に、エージェントごとのページがあります。

### エージェントがlauncherに表示されないのはなぜですか？ {#why-does-my-agent-not-appear-in-the-launcher}

選択したマシンで、LeapMuxがエージェントのプログラムを見つけられなかったためです。そのマシンで新しいターミナルを開き（Windowsの場合は、WSLではなくPowerShell）、`claude`などのエージェントのコマンドが動作することを確認してください。その後、エージェントの一覧の検索フィールドの横にある更新ボタンをクリックしてください。そのほかの原因は、「[エージェントとターミナルの問題を解決する](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)」で説明しています。

### APIキーなどの環境変数は、どこに設定しますか？ {#where-do-i-put-an-api-key-or-another-environment-variable}

エージェントを実行するマシンで、`~/.zshrc`などのシェルの起動ファイルに書いてください。LeapMuxは、シェルを通じて各エージェントを起動します。そのため、新しいエージェントにはこの変数が渡され、実行中のエージェントには**Restart Agent…**\ の実行後に渡されます。渡されない場合は、「[エージェントとターミナルの問題を解決する](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent)」を参照してください。

### 1つのエージェントで、2つのアカウントや別のAPIエンドポイントを使えますか？ {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMuxには、そのための設定がありません。各エージェントは、自身のプログラムのアカウントとエンドポイントを使うためです。別のエンドポイントは、そのプログラムの設定、またはシェルの起動ファイルの変数で指定してください。2つ目のアカウントを同時に使うには、[別のマシン](/docs/machines/ssh-hosts/)でエージェントを実行してください。

### LeapMuxを更新または削除するには、どうすればよいですか？ {#how-do-i-update-or-remove-leapmux}

LeapMux Desktopは、自動では更新されません。古いバージョンに新しいバージョンを上書きインストールしてください。Homebrewでインストールした場合は、`brew upgrade`を実行してください。システムごとの手順は、削除の手順も含めて、「[LeapMuxをインストールする](/docs/getting-started/installation/)」にあります。

## エージェントとの作業 {#work-with-agents}

### エージェントは、確認なしで何を実行できますか？ {#what-can-an-agent-do-without-asking-me}

エージェントとそのモードによって異なります。モードは、起動する前にlauncherに表示されます。LeapMuxが承認を勝手に無効にすることはありません。ただし、Piなど、承認の仕組みがないエージェントもあります。各モードについては、「[権限と承認](/docs/agents/permissions/)」で説明しています。

### エージェントが互いのファイルを上書きすることはありますか？ {#do-my-agents-overwrite-each-others-files}

同じフォルダーで作業している場合は、上書きする可能性があります。エージェントに専用のファイルと専用のブランチを用意するには、launcherで**Create New Worktree**を選択してください。方法は、「[Worktreeとブランチ](/docs/workspace/worktrees-and-branches/)」で説明しています。

### 新しいworktreeに`.env`と`node_modules`がないのはなぜですか？ {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

新しいworktreeに入るのは、コミット済みのファイルだけです。Gitが無視するファイルを、LeapMuxはコピーしません。最初に、`.env`のコピーと依存関係のインストールをエージェントに依頼してください。そのまま貼り付けて使えるメッセージが、「[新しいworktreeを準備する](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree)」にあります。

### 変更へのコメントをエージェントに送るには、どうすればよいですか？ {#how-do-i-send-comments-on-a-change-to-the-agent}

差分を開き、行を選択し、メモを添えてメッセージに引用してください。各手順は、「[変更をレビューしてコメントを送る](/docs/guides/review-a-change/)」で説明しています。

### 正しく動作しないボタンをエージェントに示すには、どうすればよいですか？ {#how-do-i-show-the-agent-a-broken-button}

LeapMuxのブラウザータブでページを開き、ボタンを指定し、メモを添えてエージェントに送ってください。各手順は、「[ページの要素を指定して修正する](/docs/guides/fix-a-page-element/)」で説明しています。

### プルリクエストを作成するには、どうすればよいですか？ {#how-do-i-open-a-pull-request}

LeapMuxには、プルリクエストの機能がありません。エージェントに作成を依頼するか、ターミナルタブで`gh pr create`などのツールを実行してください。差分からプルリクエストまでの流れは、「[変更をレビューしてコメントを送る](/docs/guides/review-a-change/)」で説明しています。

### エージェントが対応を待っていることは、どうすればわかりますか？ {#how-do-i-know-that-an-agent-needs-me}

左サイドバーに、対応を待っているタブがすべて表示されます。`⇧⌘A` / `Ctrl+Shift+A`を押すと、対応を待っている次のタブに移動します。また、エージェントが作業を終えたときや質問をしたときに、LeapMuxは音を鳴らします。スマートフォンにプッシュ通知を送ることはありません。「[Workspaceを管理する](/docs/workspace/workspaces/#see-which-tabs-need-you)」を参照してください。

### ディスクを圧迫している古いworktreeを削除するには、どうすればよいですか？ {#how-do-i-remove-old-worktrees-that-fill-my-disk}

LeapMuxのターミナルで`leapmux worktree list`を実行すると、リポジトリのworktreeが出力されます。`leapmux worktree remove <path>`は、1つのworktreeをそのブランチとともに削除します。未コミットの変更や、ほかのどこにも存在しないコミットがある場合、このコマンドは何も削除せずに終了します。アプリでの操作方法は、「[古いworktreeを整理する](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)」で説明しています。

## ほかのデバイス、マシン、ユーザー {#other-devices-machines-and-people}

### LeapMuxを閉じたときやノートPCがスリープしたときも、エージェントは動き続けますか？ {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

LeapMux Desktopのウィンドウを閉じると、エージェントは停止します。ただし、**Tray icon**（Macでは**Menu bar icon**）を有効にしている場合は停止しません。エージェントを実行しているコンピューターがスリープすると、エージェントは、そのコンピューターが復帰するまで待機します。「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」では、すべてのケースを説明しています。

### コンピューターを再起動した後、何が復元されますか？ {#what-comes-back-after-i-restart-the-computer}

workspace、タブ、チャットが復元され、各エージェントは会話を続けます。シェルとその中のプログラムは再起動によって終了しますが、タブには最後の画面が残ります。詳しくは、「[停止する条件と動き続ける条件](/docs/machines/keep-agents-running/)」を参照してください。

### スマートフォンからLeapMuxを使えますか？ {#can-i-use-leapmux-from-my-phone}

はい。スマートフォンのWebブラウザーで使えます。スマートフォンから、LeapMuxが動作しているコンピューターに接続できる必要があります。また、先にパスワードを設定してください。手順は、「[スマートフォンや別のコンピューターで使う](/docs/machines/phone-and-other-devices/)」にあります。

### NATやファイアウォールの内側にあるマシンを使えますか？ {#can-i-use-a-machine-behind-nat-or-a-firewall}

はい。そのマシンから、自分で運用するHubに向けて接続するため、マシンのポートを開放する必要はありません。手順は、「[SSHで接続できないマシンを追加する](/docs/machines/outbound-worker/)」にあります。

### 自分が使っているLeapMuxを、ほかの人も使えますか？ {#can-other-people-use-my-leapmux}

LeapMux Desktopと`leapmux up`のアカウントは1つだけで、1人で使うものです。複数の人で使うには、Hubを運用し、1人ずつアカウントを作成してください。互いのworkspaceは見えません。「[自分のサーバーでHubを運用する](/docs/guides/host-a-hub/)」を参照してください。

## データと問題 {#data-and-problems}

### LeapMuxはデータをどこに保存しますか？ {#where-does-leapmux-keep-my-data}

ユーザー自身のマシンに保存されます。macOSとLinuxでは`~/.local/share/leapmux`、Windowsでは`%LOCALAPPDATA%\leapmux\data`です。チャットとターミナルの出力は、エージェントを実行するマシンにあります。それぞれのデータの保存場所は、「[暗号化とデータ](/docs/security/encryption-and-data/)」に一覧があります。

### LeapMuxは日常の業務に使える状態ですか？ {#is-leapmux-ready-for-daily-work}

LeapMuxはプレリリース版のソフトウェアであり、新しいバージョンでコマンドや設定が変わる可能性があります。更新する前に、データをバックアップしてください。方法は、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」で説明しています。

### うまく動作しないときは、どうすればよいですか？ {#what-do-i-do-when-something-does-not-work}

「[トラブルシューティング](/docs/troubleshooting/)」で、該当する症状を探してください。ログの場所も記載しています。それでも解決しない場合は、[GitHub Issues](https://github.com/leapmux/leapmux/issues)でバグを報告するか、[GitHub Discussions](https://github.com/leapmux/leapmux/discussions)で質問してください。
