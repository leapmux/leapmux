---
title: "自分のマシン（Worker）"
description: "Workersの一覧の見方を説明します。どのマシンがオンラインかを見たり、再接続・停止・再起動・更新を行ったり、鍵が変更されたマシンを確認したりできます。"
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

このページでは、左サイドバーの**Workers**セクションを説明します。このセクションには、エージェントを実行するマシンが表示され、そこから各マシンを操作できます。

Workerは、マシンで動作し、そのマシンのエージェント、ターミナル、ブラウザータブを起動するLeapMuxの構成要素です。Soloモードでは、LeapMuxがユーザーのコンピューターでWorkerを1つ自動的に起動します。追加したマシンは、それぞれ専用の行に表示されます。

## 一覧の見方 {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="4台のマシンが表示されたWorkersセクション。青いCPUアイコンとSSHバッジ付きのml-train、オレンジ色のLinuxアイコンのgpu-devbox、青緑色のmacOSアイコンのLocalには緑色の点があり、staging-boxには黄色の点、「Unknown host key」というテキスト、Verify Keyボタンがある画面" caption="1つの行が1台のマシンです。アプリ全体を通して色付きアイコンでマシンを見分けられ、点はマシンの状態を示します。" >}}

- **緑色の点:** マシンはオンラインです。
- **赤色の点:** マシンはオフラインです。そのタブには最後の内容が表示されますが、操作はできません。
- **黄色の点:** マシンに対応が必要です。理由は、名前の下の行に表示されます。
- **SSHバッジ:** LeapMuxは、このマシンに[SSHで](/docs/machines/ssh-hosts/)接続しています。

各マシンには、初回登録時または初回起動時に、オペレーティングシステム（Linux、macOS、Windows）に対応するアイコンと、現在のテーマパレットの色が割り当てられます。マシンが2台以上ある場合、LeapMuxはチェックアウト、フォルダー、タブにマシンの色付きアイコンを表示し、それぞれがどのマシンに属するかを見分けられるようにします。場所が1つだけのワークスペースの行では、アイコンがタイトルの前に表示されます。チェックアウトやフォルダー内のタブでは、子タブが別のマシンで動作している場合を除き、重複するマシンアイコンは省略されます。

行をクリックすると、そのマシンへの[トンネル](/docs/machines/tunnels/)が表示されます。バージョン、オペレーティングシステム、すべての操作を表示するには、行の`⋯`メニューを開くか、行を右クリックします。メニューには**Check Agents…**（そのマシンを展開した状態で**Preferences → Agents**を開く）と**Automation Runs…**（終了した[オートメーションの実行](/docs/automations/runs/#cleanup-of-old-runs)をそのマシンに何件残すかを設定する）もあります。名前を変更するには、名前をダブルクリックします。

### マシンのアイコンと色を変更する {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="gpu-devboxのCustomize Workerダイアログ。サンプルのチェックアウト行を含むライブプレビュー、テーマの色見本13色（オレンジを選択中）、Randomボタン、アイコンのカテゴリー別タブ、検索ボックス、グリッド状に並んだアイコンを示す画面" caption="マシンに使うテーマの色とアイコンを選択します。" >}}

1. **Workers**でマシンのアイコンをクリックするか、`⋯`メニューを開いて**Change Icon & Color…**\ を選択します。
2. テーマパレットから色を選ぶか、**Random**をクリックして別の色にします。
3. アイコンを選び、**Save**をクリックします。**OS & Devices**にはUbuntu、Debian、FedoraなどのLinuxディストリビューションのアイコンがあります。**Server & Cloud**にはDockerやKubernetesなどのプラットフォームのアイコンがあります。検索ボックスでは、Lucideの全アイコンを含むすべてのカテゴリーを検索できます。

選択した内容はマシンに保存され、テーマを切り替えると自動的に調整されます。`leapmux daemon worker register`に`--icon`と`--icon-color`を渡して指定することもできます。たとえば、`--icon os:ubuntu`、`--icon platform:docker`、`--icon lucide:rocket`のように指定します。

エージェントタブ、ターミナルタブ、ブラウザータブを開くときは、ランチャーの**Worker**メニューでマシンを選択します。

## マシンを追加する {#add-a-machine}

| 状況 | 対処 |
| --- | --- |
| `ssh`でマシンに接続できる | セクションのヘッダーにある`>_`をクリックします。「[SSHでマシンを追加する](/docs/machines/ssh-hosts/)」を参照してください。 |
| `ssh`で接続できない、Windowsが動作している、または自分のコンピューターの電源が切れていても接続できる必要がある | セクションのヘッダーにある\ **+**\ をクリックします。「[SSHで接続できないマシンを追加する](/docs/machines/outbound-worker/)」を参照してください。 |
| このコンピューターを追加したいが、LeapMux Desktopが別のマシンのHubに接続している | **Preferences → Desktop → Run local Worker on this device**をオンにします。 |

最後の行のローカルWorkerは、LeapMux Desktopが開いていて、サインインしている間だけ動作します。サインアウトする、**Switch Mode…**\ を選択する、またはアプリを終了すると、そのエージェントは停止します。

## マシンがオフラインの場合 {#when-a-machine-is-offline}

Workerは自動的に再接続します。失敗するたびに待ち時間は長くなりますが、約4分を超えることはありません。再接続を早めるためにWorkerを再起動しないでください。再起動すると、そのエージェントとシェルが終了します。

名前の下の行に、問題の内容が表示されます。

| テキスト | 意味 | ボタン |
| --- | --- | --- |
| **Worker offline** | マシンがHubに接続されていません。 | **Refresh Status**をクリックすると、状態を再取得します。 |
| **Connection interrupted** | マシンはオンラインですが、このウィンドウとマシンの接続が切れました。 | **Retry Connection**をクリックすると、すぐに接続します。 |
| **Reconnecting…** | このコンピューターのローカルWorkerが、次の接続の試行を待っています。 | **Reconnect**をクリックすると、すぐに接続します。 |
| **Local Worker failed** | このコンピューターのローカルWorkerが起動しませんでした。 | **Retry Local Worker**をクリックすると、もう一度起動します。 |
| **SSH disconnected**または**Sign-in required** | SSH接続が切れました。 | 「[再接続する](/docs/machines/ssh-hosts/#reconnect)」を参照してください。 |
| **Unknown host key** | `ssh`を実行するコンピューターが、このSSHマシンの鍵を認識していません。 | **Verify Key**をクリックすると鍵が表示され、[比較](/docs/machines/ssh-hosts/#check-the-key-of-the-machine)できます。 |
| **Host key changed** | SSHマシンが、以前とは異なる鍵を提示しています。 | **Verify Key**をクリックすると、新しい鍵と[手順](/docs/machines/ssh-hosts/#ssh-host-key-changed)が表示されます。 |

ゲートウェイがオフラインであると表示された場合は、その行に示されたマシンを起動してください。このマシンへの[SSH接続](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)は、そのマシンが行います。

マシンがオフラインのままの場合は、電源が入っていること、スリープしていないこと、ネットワークに接続されていることを確認してください。次に、そのマシンで`leapmux daemon worker status`を実行してください。そのほかの原因については、「[マシンとネットワークの問題を解決する](/docs/troubleshooting/workers-and-network/)」を参照してください。

## マシンを停止または再起動する {#stop-or-restart-a-machine}

停止と再起動のどちらでも、そのマシンのエージェント、シェル、ブラウザータブ、トンネルは、どのワークスペースのものもすべて終了します。マシンの登録は維持され、LeapMuxは会話と各ターミナルの最後の画面を保持します。このマシンがほかのマシンにSSHで接続している場合、その接続も終了します。ただし、接続先のエージェントは動き続けます。

1. マシンのメニューを開き、**Restart Worker…**\ または**Stop Worker…**\ を選択します。
2. **View Affected Tabs**を開き、重要な作業が実行中でないことを確認します。
3. **Restart Worker**または**Stop Worker**をクリックします。実行中の作業がある場合、再起動のボタンには**Stop Work and Restart**と表示されます。60秒を超えて待った場合は、一覧が古くなっている可能性があるため、先に**Check Again**をクリックします。

再起動した後、エージェントは自動的に再び起動し、会話を維持します。再起動によって中断したターンは再開されません。「[停止した後に復元されるもの](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)」を参照してください。

停止した後にもう一度起動する方法は、Workerの実行方法によって異なります。

| Workerの実行方法 | もう一度起動する方法 |
| --- | --- |
| バックグラウンドサービス | マシンで`leapmux daemon worker start`を実行します。次のログイン時またはシステム起動時にも起動します。 |
| SSH | マシンのメニューで**Connect SSH**または**Reconnect SSH**を選択します。 |
| LeapMux DesktopのローカルWorker | **Run local Worker on this device**をもう一度オンにします。 |
| ターミナルで実行した`leapmux daemon worker run` | コマンドをもう一度実行します。 |

LeapMuxは、マシンで使えない操作を無効にします。

- **Soloモードの自分のコンピューター:** WorkerはLeapMux自体の一部です。LeapMux Desktopを終了してもう一度開くか、`leapmux daemon solo restart`を実行してください。
- **LeapMux DesktopのローカルWorker:** 停止できるのは、そのコンピューターからだけです。再起動するには、アプリを再起動してください。
- **コンテナー:** Workerを再起動できますが、停止できるのはコンテナーのツールだけです。
- **オフラインのマシン、または管理者権限で動作するWorker:** そのマシン自体でコマンドを使ってください。

ダイアログに**Restart unconfirmed**または**Stop unconfirmed**と表示された場合は、LeapMuxが結果を確認する前に接続が切れています。もう一度試す前に、マシンを確認してください。

同じメニューの**Restart Hermes Gateway…**\ は、別のサービスを操作します。「[Hermesゲートウェイを再起動する](/docs/agents/hermes-gateway/)」を参照してください。

## マシンのバージョンが異なる場合 {#when-a-machine-has-another-version}

マシンのLeapMuxは、Hubと同じバージョンにしてください。バージョンが異なると、一部のタブを再び開けません。名前の下の行に、次のいずれかのテキストが表示されます。

- **Update available:** LeapMuxが、このSSHマシンを更新できます。**Update**をクリックしてください。「[マシンのLeapMuxを更新する](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)」を参照してください。
- **Newer than Hub**または**Build mismatch:** **Details**をクリックすると、バージョンを比較し、コマンドをコピーできます。

バックグラウンドサービスの場合は、Hubと同じバージョンをマシンにインストールし、そのマシンでWorkerを再起動してください。この操作により、エージェントとシェルは終了します。コンテナーの場合も含めて、手順については「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」を参照してください。

## マシンの鍵が変更された場合 {#when-the-key-of-a-machine-changed}

各Workerには、自身の身元を証明する鍵があります。LeapMuxは、最初の接続時にこの鍵を記憶します。その後、鍵が異なっていた場合、LeapMuxはマシンに何も送らず、**Worker public key changed**を開きます。

これはまれにしか起こりません。Workerは同じ鍵を使い続けます。もう一度登録したマシンは新しいマシンとして扱われるため、この警告は表示されません。鍵が異なる場合、別のプログラムがユーザーのマシンになりすましている可能性があります。受け入れる前に、鍵を確認してください。

{{< screenshot src="worker-key-mismatch" alt="想定される鍵と提示された鍵それぞれのSHA-256値と完全な公開鍵、RejectボタンとAcceptボタンが表示されたWorker public key changedダイアログ" caption="Announcedの値を、マシン自体で確認した値と比較します。" >}}

1. **Announced**の下にある**SHA-256**の値をコピーし、**Reject**をクリックします。
2. `ssh`を使うなどして、LeapMuxを使わずに、マシンでシェルを開きます。
3. Workerの状態を表示します。

   ```bash
   leapmux daemon worker status
   ```

4. `Key SHA-256`の行を、コピーした値と比較します。
5. 値が一致する場合は、**Workers**でマシンのメニューを開き、**Verify Worker Key…**\ を選択します。ダイアログで**Accept**をクリックし、もう一度クリックして確定します。
6. 値が一致しない場合は、鍵を受け入れないでください。Hubを運用している人に知らせてください。

次のマシンでは、手順3のコマンドが異なります。

- **SoloモードのLeapMux Desktop、または`leapmux up`を使っているコンピューター:** `leapmux daemon solo status`
- **コンテナーのWorker:** `docker exec <container> leapmux daemon worker status`
- **LeapMuxがSSHで接続するマシン:** 次の出力の最後の行にある`key_sha256`が、確認する値です。

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### コマンドが鍵を拒否する場合 {#when-a-command-refuses-the-key}

`leapmux`コマンドは、アプリとは別に鍵を記憶します。鍵を拒否すると、コマンドは`presented`の後ろに新しい値を出力します。同じ方法で、この値を比較してください。正しい場合は、コマンドが失敗したコンピューターで、古い鍵を削除してください。

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

失敗したコマンドで`--hub`を使っていた場合は、ここでも同じ`--hub`を指定してください。次の接続で、新しい鍵が保存されます。

Workerも、ユーザーのほかのWorkerの鍵を記憶します。この鍵は、ワークスペースのタイトルと共有メモリの変更を送るときと、タブの中で開いたトンネルに使います。鍵が保存済みのものと異なる間、相手のマシンに変更は届かず、そのことが**Preferences → Memory**に表示されます。新しい鍵が正しいことを確認した後、鍵を拒否しているマシンで、保存済みの鍵を削除してください。

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

このアプリまたはブラウザーが信頼している各鍵のSHA-256値を確認するには、**Preferences → Advanced → Trusted Worker keys**を開いてください。

## マシンを削除する {#remove-a-machine}

メニューの**Deregister…**\ は、マシンで動作しているものをすべて終了し、マシンをLeapMuxから削除します。SSHマシンの場合は、代わりに[**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)がメニューに表示されます。そのマシンを再び使うには、もう一度追加してください。マシンのディスクに残るものについては、「[Workerを管理する](/docs/self-hosting/managing-workers/#remove-a-worker)」を参照してください。

これが唯一のマシンの場合は、[ワークスペースのタイトルと共有メモリ](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)も失われます。その場合、ダイアログで、これに同意するよう求められます。

## 関連ページ {#related}

- [停止する条件と動き続ける条件](/docs/machines/keep-agents-running/): 各操作がエージェントに与える影響を確認します。
- [別のマシンのサービスに接続する](/docs/machines/tunnels/): この一覧に表示されるトンネルを説明します。
- [信頼モデル](/docs/security/trust-model/): LeapMuxが鍵を記憶する理由と、Hubから見えるものを説明します。
