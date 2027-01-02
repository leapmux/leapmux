---
title: "用語集"
description: "LeapMuxとそのドキュメントで使われる用語の意味を、agentからworktreeまで説明します。各項目には、短い定義と、その用語を説明するページへのリンクがあります。"
type: docs
weight: 6
source_blob: ce82ced4e3a4071415c7ea21701a39c1e627d92c
---

このページでは、LeapMuxとそのドキュメントで使われる用語を定義します。どの項目にも、詳しい内容を説明するページへのリンクがあります。

## A {#a}

### Active client（アクティブなクライアント） {#active-client}

自分のすべてのデバイスの中で、最後に使った1つのウィンドウまたはブラウザーのタブです。エージェントがターンを終えたときに音を鳴らすのは、アクティブなクライアントだけです。「[ターンの終了を音で知る](/docs/workspace/attention/#hear-when-a-turn-ends)」を参照してください。

### Agent（エージェント） {#agent}

Claude CodeやCodexなど、ユーザーに代わってコードを書き、コマンドを実行するプログラムです。LeapMuxは{{< agent-provider-count >}}種類のエージェントに対応しています。それぞれを専用のエージェントタブで実行し、ユーザーがマシンにインストールしたコマンドを使用します。「[エージェントとチャットする](/docs/agents/chat/)」を参照してください。

### Agent Skill {#agent-skill}

複数のエージェントに作業を分割する方法など、1つの作業のやり方をエージェントに教える指示のファイルです。LeapMuxには、一連のAgent Skillが含まれています。「[Agent Skills](/docs/cli/agent-skills/)」を参照してください。

### App（アプリ） {#app}

`leapmux`コマンドや自作のツールなど、LeapMuxのアカウントへのアクセスを要求するプログラムです。その権限は、[同意ページ](#consent-page)で許可または拒否します。「[アカウントと接続済みアプリ](/docs/preferences/account/)」を参照してください。

### App registration（アプリの登録） {#app-registration}

[アプリ](#app)についてHubに登録された情報です。アプリの名前、アプリが戻り先にできるアドレス、アプリが要求できる権限が含まれます。自分で登録したアプリは自分にだけ表示され、管理者が登録したHub全体のアプリはすべてのユーザーに表示されます。「[アプリの認可](/docs/self-hosting/app-authorization/)」を参照してください。

### Approval prompt（承認リクエスト） {#approval-prompt}

コマンドの実行などを行ってよいかどうかをエージェントが尋ねる、コンポーザーの上に表示されるメッセージです。エージェントは、回答があるまで待機します。「[権限と承認](/docs/agents/permissions/#answer-an-approval-prompt)」を参照してください。

### Artifact（アーティファクト） {#artifact}

レポート、図、表、画像、Webページなど、エージェントやスクリプトがLeapMuxに保存するドキュメントです。変更するたびに新しいバージョンが作成されます。「[アーティファクト](/docs/workspace/artifacts/)」を参照してください。

### Artifact group（アーティファクトグループ） {#artifact-group}

1回のテスト実行のスクリーンショットとレポートなど、関連する[アーティファクト](#artifact)をまとめたフォルダーです。サブグループを含めることができ、グループ内の各アーティファクトは独自のバージョンを保持します。「[アーティファクトグループ](/docs/workspace/artifact-groups/)」を参照してください。

### Automation（オートメーション） {#automation}

ユーザーのいずれかのWorkerでエージェントを起動したり、ターミナルでコマンドを実行したりする定期タスクです。各オートメーションは専用のワークスペースを持ち、実行の一覧を保持します。「[オートメーション](/docs/automations/)」を参照してください。

## B {#b}

### Branch prefix（ブランチの接頭辞） {#branch-prefix}

**Create New Worktree**または**Create New Branch**を使用するときに、[オートメーション](#automation)が実行ごとに生成するブランチ名の固定の先頭部分です（例: `automation/ci`）。「[オートメーションを作成する](/docs/automations/create-an-automation/)」を参照してください。

### Browser tab（ブラウザータブ） {#browser-tab}

Webページを表示するタブです。ブラウザーは、ユーザーのいずれかのマシンで動作するため、そのマシンの`localhost`にあるページも表示できます。ユーザーとエージェントの両方が使えます。「[ブラウザータブ](/docs/workspace/browser/)」を参照してください。

## C {#c}

### Channel（チャネル） {#channel}

アプリと1つのWorkerの間の、暗号化された接続です。Hubはデータを受け渡しますが、内容は読み取れません。「[暗号技術](/docs/security/cryptography/)」を参照してください。

### Checkout（チェックアウト） {#checkout}

Gitリポジトリの作業コピーが入ったディレクトリです。`git clone`で作成したメインのチェックアウトか、それにリンクされた[worktree](#worktree)のどちらかです。「[Worktreeとブランチ](/docs/workspace/worktrees-and-branches/)」を参照してください。

### Child tab（子タブ） {#child-tab}

別のタブに属するタブです。たとえば、1つ目のエージェントが開いた2つ目のエージェントがこれに当たります。サイドバーでは親タブの下に表示され、親タブを閉じると子タブも閉じます。「[タブを開く](/docs/workspace/open-a-tab/#open-a-child-tab)」を参照してください。

### Composer（コンポーザー） {#composer}

チャットの下にあるメッセージ入力欄です。**+**\ メニュー、**Send**ボタン、ステータスバーがあります。「[エージェントとチャットする](/docs/agents/chat/)」を参照してください。

### Condition（条件） {#condition}

スケジュールまたはチェックによる各実行の前に[オートメーション](#automation)が実行する、任意の**Only if**シェルコマンドです。終了コード`0`で実行を許可し、`1`でスキップし、`2`以上はエラーになります。「[チェックと条件](/docs/automations/checks/)」を参照してください。

### Connected app（接続済みアプリ） {#connected-app}

自分のアカウントの使用を許可した[アプリ](#app)です。アプリは、動作するマシンごとに別々の認証情報を保持します。そのため、1台のマシンのアクセス権だけを取り消せます。「[アカウントと接続済みアプリ](/docs/preferences/account/#connected-apps)」を参照してください。

### Consent page（同意ページ） {#consent-page}

[アプリ](#app)が要求している内容をHubが表示するページです。**Deny**ボタンと**Allow**ボタンがあります。「[アカウントと接続済みアプリ](/docs/preferences/account/#decide-whether-to-allow-an-app)」を参照してください。

## D {#d}

### Delegation token（委任トークン） {#delegation-token}

Workerのタブの中で、`leapmux`コマンドがサインインなしで動作するために使う認証情報です。Workerは、すべてのエージェントとターミナル用に1つを保持します。この認証情報を使うと、ユーザーのすべてのWorkerとワークスペースをそのユーザーとして操作できますが、アカウントの変更や、HubまたはWorkerの管理はできません。そのWorkerで最後のエージェントまたはターミナルが閉じると、失効します。「[サインインと権限の昇格](/docs/security/authentication/)」を参照してください。

### Distributed mode（Distributedモード） {#distributed-mode}

Hubを1台のコンピューターで、Workerをほかのコンピューターで実行する、LeapMuxの実行方法です。これと対になるのは[Soloモード](#solo-mode)です。「[構成を選ぶ](/docs/getting-started/choose-a-setup/)」を参照してください。

### Draft（下書き） {#draft}

まだ起動していない新しいタブです。LeapMuxは、その文章と選択内容を、使用中のブラウザーに最大30日間保存します。「[タブを開く](/docs/workspace/open-a-tab/#drafts)」を参照してください。

## E {#e}

### Effort（推論強度） {#effort}

エージェントが行動する前にどの程度考えるかを決める設定です。選択できるレベルはモデルによって異なります。「[エージェントとチャットする](/docs/agents/chat/#effort)」を参照してください。

### Elevation（権限の昇格） {#elevation}

本人確認を行ってから{{< duration elevation-window >}}の間、新しいパスワードの設定など、機密性の高い変更をLeapMuxが許可する状態です。本人確認には、パスワードまたはパスキーを使います。どちらもないアカウントでは、連携済みのプロバイダーでもう一度サインインします。この本人確認は、ステップアップ認証（step-up）とも呼ばれます。「[サインインと権限の昇格](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)」を参照してください。

### End-to-end encryption（エンドツーエンド暗号化） {#end-to-end-encryption}

アプリからWorkerまでの暗号化です。間にあるHubは、チャット、ターミナル、ファイルの内容を読み取れません。量子コンピューターにも耐えるアルゴリズムを使用しています。「[信頼モデル](/docs/security/trust-model/)」を参照してください。

### Event（イベント） {#event}

[オートメーション](#automation)の[実行](#run)を開始する、**Starts on**の下のスケジュール、チェックコマンド、Webhookのいずれかです。1つのオートメーションに複数のイベントを設定するとORとして動作します。「[オートメーションを作成する](/docs/automations/create-an-automation/)」を参照してください。

## F {#f}

### Floating window（フローティングウィンドウ） {#floating-window}

LeapMuxの中でタイルの上に重なって表示され、移動とサイズ変更ができるウィンドウです。タブを入れることができ、独自のタイルも持てます。「[タイルとフローティングウィンドウ](/docs/workspace/layout/#float-a-tab-above-the-tiles)」を参照してください。

### Frontend {#frontend}

LeapMuxのうち、ユーザーの目に見える部分です。ブラウザーで開いたWebページ、またはLeapMux Desktopのウィンドウを指します。「[LeapMuxの仕組み](/docs/getting-started/how-it-works/)」を参照してください。

## G {#g}

### Gateway Worker（ゲートウェイWorker） {#gateway-worker}

別のマシンへのSSH接続を開くWorkerです。自身のコンピューターにあるSSH鍵とSSHの設定を使用します。「[SSHでマシンを追加する](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)」を参照してください。

### Git mode（Gitモード） {#git-mode}

新しいタブの作業場所を決める、ランチャーの選択項目です。選択したフォルダー、別のブランチ、[worktree](#worktree)のいずれかで作業します。デフォルトは**Use Current State**です。「[Worktreeとブランチ](/docs/workspace/worktrees-and-branches/#the-five-git-modes)」を参照してください。

### Grid（グリッド） {#grid}

行と列に分割されたタイルです。最大で20行×20列まで分割できます。「[タイルとフローティングウィンドウ](/docs/workspace/layout/#make-a-grid)」を参照してください。

## H {#h}

### Hub {#hub}

ブラウザーとWorkerをつなぐサーバーです。アカウント、ワークスペース、レイアウトを保持します。チャット、ファイル、ワークスペースのタイトル、共有メモリは、Hubからは暗号化された状態でしか見えません。「[LeapMuxの仕組み](/docs/getting-started/how-it-works/)」を参照してください。

## I {#i}

### Input queue（入力キュー） {#input-queue}

エージェントへの送信を待っているメッセージのリストです。順序の変更、メッセージの編集と予約、キューの一時停止ができます。「[メッセージのキューへの追加、予約、実行中のターンへの指示](/docs/agents/input-queue/)」を参照してください。

## L {#l}

### Landmark（目印） {#landmark}

自分のメッセージ、エラー、ターンの終わりなど、チャットの中で移動先にできる場所です。「[長いチャットで目的の場所を見つける](/docs/agents/transcript-navigation/)」を参照してください。

### Launch defaults（起動時のデフォルト） {#launch-defaults}

新しいエージェントタブ、別のエージェントが開くエージェント、新しいオートメーションの起動時のエージェント、モデル、推論強度、権限をアカウント全体で設定する、**Preferences → Agents**の項目です。「[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)」を参照してください。

### Launcher（ランチャー） {#launcher}

エージェント、ターミナル、ブラウザータブを開くフォームです。このフォームで、マシン、フォルダー、オプションを選択します。「[エージェントを起動する](/docs/agents/start-an-agent/)」を参照してください。

### `leapmux`コマンド {#leapmux-command}

LeapMuxのコマンドラインです。アプリで行う操作をシェルで実行できます。短縮名は`lmx`です。LeapMuxのタブでは、LeapMux Desktopの`.AppImage`ファイルを使っている場合を除き、最初から使えます。「[コマンドラインを使う](/docs/cli/cli-guide/)」を参照してください。

### LeapMux Desktop {#leapmux-desktop}

macOS、Windows、Linux用のアプリです。すべてを自分のコンピューターで実行することも、別のコンピューターのHubに接続することもできます。「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。

### Local Worker（ローカルWorker） {#local-worker}

リモートのHubを使っている間に、LeapMux Desktopがユーザーのコンピューターで実行できるWorkerです。**Run local Worker on this device**で有効にします。「[環境設定](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)」を参照してください。

## N {#n}

### Network Worker（ネットワークWorker） {#network-worker}

ブラウザー自体が動作するWorkerとは別に、ブラウザータブが使うネットワークを提供する2つ目のWorkerです。「[ブラウザータブ](/docs/workspace/browser/#use-the-network-of-another-machine)」を参照してください。

## P {#p}

### Permission（権限） {#permission}

`file:read`や`terminal:write`など、[アプリ](#app)がアカウントに対して実行できることの1つです。技術用語ではスコープ（scope）といいます。権限によって、アプリがユーザー自身より多くの権利を得ることはありません。「[アプリの認可](/docs/self-hosting/app-authorization/#permissions)」を参照してください。

### Permission mode（権限モード） {#permission-mode}

エージェントが、どのような場合に実行前の確認を求めるかを決める設定です。エージェントごとに独自のモードがあります。「[権限と承認](/docs/agents/permissions/)」を参照してください。

### Permission preset（権限のプリセット） {#permission-preset}

エージェントの権限に関するすべての設定を、エージェントごとの名称の違いにかかわらず、一度に設定する選択肢です。たとえば、**Smart permissions**や**Bypass permissions**があります。「[権限と承認](/docs/agents/permissions/)」を参照してください。

### Pin（ピン留め） {#pin}

何かを今の場所にとどめておくための印です。ピン留めしたタブは一覧の先頭に保たれ、ピン留めを解除するまで閉じられません。「[タブ](/docs/workspace/tabs/#pin-a-tab)」を参照してください。ピン留めしたワークスペースは、ほかのワークスペースの上に表示されます。「[ワークスペースを管理する](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)」を参照してください。ピン留めしたチェックアウトは、最後のタブを閉じた後もサイドバーに残ります。「[ワークスペースを管理する](/docs/workspace/workspaces/#pin-a-repository-or-a-folder)」を参照してください。ピン留めされた鍵とは、デバイスが信頼するWorkerの鍵のことです。「[自分のマシン（Worker）](/docs/machines/workers/)」を参照してください。

### Primary folder（プライマリフォルダー） {#primary-folder}

エージェントに複数のフォルダーを指定した場合に、エージェントが起動するフォルダーです。Gitモードは、このフォルダーだけに適用されます。「[エージェントを起動する](/docs/agents/start-an-agent/#give-the-agent-more-folders)」を参照してください。

### Provider（プロバイダー） {#provider}

Claude CodeやCodexなど、エージェントの種類です。サインインプロバイダーは別のもので、GitHubなど、そのアカウントでHubにサインインできるサービスを指します。「[エージェント機能マトリックス](/docs/reference/agent-feature-matrix/)」と「[サインインプロバイダー](/docs/self-hosting/sign-in-providers/)」を参照してください。

### PTY {#pty}

疑似端末（pseudo-terminal）のことです。LeapMuxなどのプログラムが本物のシェルを実行できるようにする、オペレーティングシステムの機能です。ターミナルタブは、それぞれ1つのPTYを使用します。「[ターミナル](/docs/workspace/terminals/)」を参照してください。

## Q {#q}

### Quake terminal（Quakeターミナル） {#quake-terminal}

``⌃` `` / ``Ctrl+` ``を押して、どのタブの上でも開閉できるシェルです。同じマシンの同じフォルダーで作業するタブは、すべて1つのQuakeターミナルを共有します。「[ターミナル](/docs/workspace/terminals/#quake-terminal)」を参照してください。

## R {#r}

### Random delay（ランダムな遅延） {#random-delay}

[オートメーション](#automation)イベントの予定時刻の後に設ける任意の時間幅です。LeapMuxは実行ごとにその時間幅の中からランダムな開始時刻を選びます。「[Start（ランダムな遅延）で実行を分散する](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay)」を参照してください。

### Registration key（登録キー） {#registration-key}

ブラウザーでの承認なしで、1台のマシンがHubに参加することを許可するキーです。スクリプトで使います。使えるのは1回だけで、有効期間は{{< duration registration-key-ttl >}}間です。「[スクリプトから登録する](/docs/self-hosting/managing-workers/#register-from-a-script)」を参照してください。

### Role（ロール） {#role}

「Reviewer」（レビュー担当）のような、エージェントに任せる役割です。自分のアカウント、またはリポジトリ内の`.leapmux/conf/roles.yaml`に定義します。指示、任意の**When to use it**の説明、および順序付きのエージェント一覧（プログラム、モデル、推論強度、権限、オプション、マシン、オペレーティングシステム）を保持します。アカウントのロールにはロール適用範囲の共有メモリもありますが、リポジトリのロールにはありません。「[エージェントにロールを割り当てる](/docs/workspace/shared-memory/#give-an-agent-a-role)」を参照してください。

### Run（実行） {#run}

[オートメーション](#automation)の1回の実行です。メインタブ（エージェントまたはターミナル）、同じWorker上で開く子タブ、作成する一時的なworktreeまたはスクラッチフォルダーが含まれます。「[実行、クリーンアップ、エージェントによる変更](/docs/automations/runs/)」を参照してください。

## S {#s}

### Scratch folder（スクラッチフォルダー） {#scratch-folder}

リポジトリの外で何かを試すときに、LeapMuxが作成する新しいフォルダーです。中のファイルは、タブを閉じた後も、フォルダーの削除を選択するまでマシンに残ります。「[エージェントを起動する](/docs/agents/start-an-agent/#work-without-a-project)」を参照してください。

### Scroll rail（スクロールレール） {#scroll-rail}

長いチャットの右端の部分です。[目印](#landmark)の位置を小さなマークで示します。「[長いチャットで目的の場所を見つける](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail)」を参照してください。

### Service（サービス） {#service}

ログイン時またはコンピューターの起動時に、オペレーティングシステムが自動的に起動するプログラムです。LeapMuxはサービスとして実行できます。「[サービスとして実行する](/docs/self-hosting/services/)」を参照してください。

### Session（セッション） {#session}

エージェントとの保存済みの会話です。エージェントのマシンに保存され、再起動した後も続けられます。「[再起動、再開、フォーク](/docs/agents/restart-and-fork/)」を参照してください。

アカウントについては、1つのブラウザー、または1台のコンピューターのLeapMux Desktopのサインインをセッションといいます。「[別のデバイスをサインアウトさせる](/docs/preferences/account/#sign-out-another-device)」を参照してください。

### Shared memory（共有メモリ） {#shared-memory}

プロバイダーを問わず、自分のすべてのエージェントが読み取る情報と指示です。1件の情報を、エントリーといいます。共有メモリ全体が、自分の各マシンに保存されます。「[共有メモリとロール](/docs/workspace/shared-memory/)」を参照してください。

### Side chat（サイドチャット） {#side-chat}

会話に残さずにエージェントにする質問と、その回答、追加の質問です。「[サイドチャットで質問する](/docs/agents/side-chats/)」を参照してください。

### Snapshot（スナップショット） {#snapshot}

ある時点の状態を保存したものです。worktreeの場合は、テストの対象となる、複数のブランチを統合した結果を指します。「[マージ前に並列作業を検証する](/docs/guides/verify-parallel-work/)」を参照してください。ブラウザータブの場合は、エージェントが読み取る、ページの内容を表すテキストを指します。「[エージェントにブラウザーを使わせる](/docs/cli/agent-browser/)」を参照してください。

### Solo mode（Soloモード） {#solo-mode}

1台のコンピューターで、Hubと1つのWorkerを1つのプログラムにまとめて動作させる、1人用のLeapMuxの実行方法です。LeapMux Desktopと`leapmux up`のどちらでも実行できます。「[構成を選ぶ](/docs/getting-started/choose-a-setup/)」を参照してください。

### SSH bridge（SSHブリッジ） {#ssh-bridge}

SSHで追加したマシンがHubと通信するための接続です。SSH接続の内側を通るため、そのマシンからHubへの独自の接続は必要ありません。「[SSHのオプションとホスト鍵](/docs/machines/ssh-options/#transport)」を参照してください。

### SSH host（SSHホスト） {#ssh-host}

LeapMuxがSSHで接続するマシンです。LeapMuxは、そのマシンにWorkerを自動的にインストールします。「[SSHでマシンを追加する](/docs/machines/ssh-hosts/)」を参照してください。

### Start screen（スタート画面） {#start-screen}

LeapMux Desktopの最初の画面です。ここで**Solo**または**Distributed**を選択します。「[LeapMuxをインストールする](/docs/getting-started/installation/)」を参照してください。

### Steer（実行中のターンに指示する） {#steer}

エージェントの実行中のターンにメッセージを送り、ターンが終わる前にエージェントに読ませることです。「[メッセージのキューへの追加、予約、実行中のターンへの指示](/docs/agents/input-queue/)」を参照してください。

### Subagent（サブエージェント） {#subagent}

エージェントが、作業の一部を任せるために自ら起動する補助的なエージェントです。元のエージェントの中で動作します。サブエージェントのチャットを読むことができ、一部のエージェントではメッセージを送ることもできます。「[エージェントとチャットする](/docs/agents/chat/#follow-goals-to-dos-and-subagents)」を参照してください。

## T {#t}

### Tab（タブ） {#tab}

タイルの中の1つの項目です。Agent、Terminal、Browser、File、Image、Artifact、Artifact Group、Artifacts Library、Usage、Side Chatsの10種類があります。「[タブ](/docs/workspace/tabs/)」を参照してください。

### Tile（タイル） {#tile}

ウィンドウを区切った1つの区画です。独自のタブバーがあり、一度に1つのタブを表示します。1つのタイルは、2つのタイルまたは[グリッド](#grid)に分割できます。「[タイルとフローティングウィンドウ](/docs/workspace/layout/)」を参照してください。

### Trust on first use（初回使用時の信頼） {#trust-on-first-use}

デバイスが初回の接続時にマシンの鍵を信頼し、その後は異なる鍵を拒否するという規則です。TOFUと略されることがよくあります。LeapMuxはWorkerに、SSHはSSHホストに、この規則を使用します。「[自分のマシン（Worker）](/docs/machines/workers/#when-the-key-of-a-machine-changed)」を参照してください。

### Tunnel（トンネル） {#tunnel}

自分のコンピューターのプログラムが、データベースや開発サーバーなど、別のマシンのネットワークサービスを利用できるようにする接続です。「[別のマシンのサービスに接続する](/docs/machines/tunnels/)」を参照してください。

### Turn（ターン） {#turn}

ユーザーがメッセージを送ってから最後の返信までの、エージェントの作業です。「[エージェントとチャットする](/docs/agents/chat/)」を参照してください。

## W {#w}

### Worker {#worker}

マシンでエージェントとターミナルを実行するプログラムです。チャットを保存し、そのマシンのファイルを読み取ります。「[自分のマシン（Worker）](/docs/machines/workers/)」を参照してください。

### Working folder（作業フォルダー） {#working-folder}

エージェントまたはターミナルが作業するフォルダーです。作業フォルダーはタブごとに決まるため、1つのワークスペースで多数の作業フォルダーを使えます。「[タブを開く](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)」を参照してください。

### Workspace（ワークスペース） {#workspace}

1つの作業で使うタブの集まりで、独自のタイトルとレイアウトがあります。タブごとに、自分のどのマシンのどのフォルダーでも使えます。タイトルは自分のWorkerに保存され、Hubからは読み取れません。サインインしているどのデバイスでも、ワークスペースは同じように表示されます。「[ワークスペースを管理する](/docs/workspace/workspaces/)」を参照してください。

### Worktree {#worktree}

同じGitリポジトリに追加した別の作業ディレクトリで、専用のブランチがあります。エージェントごとに1つのworktreeを使うと、複数のエージェントが、互いのファイルを変更せずに同じプロジェクトを変更できます。「[Worktreeとブランチ](/docs/workspace/worktrees-and-branches/)」を参照してください。
