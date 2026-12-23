---
title: "比較"
description: "LeapMuxをtmux、Orca、Herdr、cmux、T3 Code、Paseoと比較します。各ツールの特徴、実行できるエージェントの数、それぞれのツールが適している場合を説明します。"
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

コーディングエージェントを並列で実行するツールは、LeapMuxのほかにもあります。このセクションでは、そのうちの6つとLeapMuxを比較します。比較対象のツールのほうが適している場合についても、各ページで説明します。

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMuxとtmux" icon="terminal" subtitle="多くの人がエージェントの実行に使っているターミナルマルチプレクサー" >}}
  {{< card link="/compare/orca/" title="LeapMuxとOrca" icon="view-grid" subtitle="Git worktreeでエージェントを並列に実行する、オープンソースのデスクトップアプリ" >}}
  {{< card link="/compare/herdr/" title="LeapMuxとHerdr" icon="collection" subtitle="ターミナルで動作するエージェントのための、オープンソースのアプリとターミナルマルチプレクサー" >}}
  {{< card link="/compare/cmux/" title="LeapMuxとcmux" icon="desktop-computer" subtitle="ターミナル、エージェントのチャット、ブラウザータブを扱うネイティブMacアプリ" >}}
  {{< card link="/compare/t3-code/" title="LeapMuxとT3 Code" icon="chat-alt-2" subtitle="デスクトップ、Web、スマートフォンでエージェントを使う、オープンソースのインターフェイス" >}}
  {{< card link="/compare/paseo/" title="LeapMuxとPaseo" icon="device-mobile" subtitle="デスクトップ、Web、スマートフォンでエージェントを使う、オープンソースの環境" >}}
{{< /cards >}}

## 結論 {#the-short-answer}

自分が所有するマシンでエージェントを実行していて、その一部がNATの内側にあり、中継サーバーを自分で運用したい場合は、**LeapMux**を選んでください。1台のサーバーを複数の人で使い、それぞれが個別にサインインして非公開のworkspaceを使う場合にも、LeapMuxが適しています。

次の場合は、ほかのツールのほうが適しています。

- **オープンソースライセンスが必要な場合:** 6つのツールはいずれも、アプリにオープンソースライセンスを採用しています。LeapMuxはソースアベイラブル（source-available）です。
- **スマートフォン向けのネイティブアプリを使いたい場合:** Orca、Herdr、cmux、T3 Code、Paseoにはアプリがあります。そのうちOrcaとcmuxのアプリはベータ版です。LeapMuxは、スマートフォンのブラウザーで動作します。
- **エージェントの横でプルリクエストとエディターを使いたい場合:** Orca、T3 Code、Paseoには両方があります。LeapMuxにはどちらもなく、プルリクエストはエージェントまたは`gh`で作成します。
- **新しいworktreeごとにセットアップスクリプトを実行したい場合:** Orca、T3 Code、Paseoはセットアップスクリプトを実行します。OrcaとPaseoは、`.env`など、Gitが無視するファイルのコピーも行います。LeapMuxは、Gitの内容だけからworktreeを作成します。
- **大きなコミュニティがある完成した製品を使いたい場合:** LeapMuxは正式リリース前のソフトウェアで、頻繁に変更されます。

## エージェントの数 {#the-number-of-agents}

LeapMuxには、{{< agent-provider-count >}}種類のエージェントに対応するチャット画面があります。「[エージェント機能マトリックス](/docs/reference/agent-feature-matrix/)」の各セルは、自動化されたE2Eテストに裏付けられています。そのほかのコマンドラインエージェントは、どれもターミナルタブで実行できます。次のように、より多くのエージェントに対応するツールもあります。

- Orcaは42種類のエージェントをセットアップでき、そのうち20種類には構造化されたチャットがあります。
- Paseoには11種類の組み込みエージェントと、Agent Client Protocol（ACP）に対応する37種類以上のエージェントのカタログがあります。
- T3 Codeには9種類の組み込みエージェントがあり、ACPレジストリにあるエージェントもすべて実行できます。
- Herdr、cmux、`tmux`は、どのエージェントでもターミナルで実行できます。Herdrのターミナルアプリは27種類のエージェントの状態を表示し、cmuxはACPに対応するエージェントをチャットとして表示します。

## 各ツールの概要 {#what-each-tool-is}

{{< compare-table >}}

ほかのツールに関する記述は、{{< compare-checked >}}の時点で、各ツールのサイト、ドキュメント、リポジトリに記載されていた内容です。これらの製品は今後も変わるため、決める前に各サイトを確認してください。

## 次のステップ {#next-steps}

- [クイックスタート](/docs/getting-started/quick-start/): 約5分で、2つのエージェントを並べて実行します。
- [tmuxなどのツールから移行する](/docs/getting-started/migrating/): 進行中の作業を引き継ぎます。
- [信頼モデル](/docs/security/trust-model/): 中継サーバーから見えるものと見えないものを確認します。
