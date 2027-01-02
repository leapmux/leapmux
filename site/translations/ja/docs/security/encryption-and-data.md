---
title: "暗号化とデータ"
description: "LeapMuxがHub、Worker、ブラウザーに保存するデータ、そのうち暗号化するもの、鍵ファイルの保護方法、鍵のローテーション方法を説明します。"
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

このページでは、LeapMuxがディスクに保存するデータを一覧で示し、それぞれの保護方法と、Hubの鍵を変更する方法を説明します。Hubを経由して転送されるデータについては、「[信頼モデル](/docs/security/trust-model/)」を参照してください。

## データの保存場所 {#where-data-is-stored}

### Hub {#on-the-hub}

Hubは、データを1つのデータベースに保存します。デフォルトでは、データディレクトリにある`hub.db`ファイルです。Hubはデータの一部を暗号化します。その鍵は、別のファイル`encryption.key`にあります。そのため、データベースだけがコピーされた場合、暗号化したデータは保護されます。データディレクトリ全体がコピーされた場合は、保護されません。

**`encryption.key`で暗号化するデータ:**

- パスワードハッシュ、パスキーの公開鍵、アカウントの環境設定
- 各セッションのIPアドレスとブラウザー
- レイアウトの変更履歴
- サインインプロバイダーとそのクライアントシークレット、登録済みのアプリ
- アプリの認証情報の名前と権限
- Hubのすべての設定

Hubは、パスワードをArgon2idでハッシュ化してから、そのハッシュを暗号化します。

**ユーザーのマシンで暗号化するデータ:** 受け取るマシンだけが復号できるように暗号化するため、Hubは、`encryption.key`を使っても、これらを復号できません。Hubは、{{< duration account-store-retention >}}後にこれらを削除します。ただし、[例外が1つあります](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)。

- ワークスペースのタイトルまたは[共有メモリ](/docs/workspace/shared-memory/)の各変更。自分のすべてのマシンが受け取るまで保存します。
- コピーを待っているマシンに送る、完全なコピー。すべてのタイトル、すべてのエントリー、それぞれの以前のバージョンが含まれます。

この暗号化の限界については、「[LeapMuxがワークスペースのタイトルを保護する仕組み](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)」を参照してください。

**ダイジェストだけを保存するデータ:** 誰も元のシークレットを読み取れません。ダイジェストは、`encryption.key`のペッパーを使ったHMAC-SHA256です。

- セッションのシークレット、アプリの認証情報、委任トークン、認可コード
- Workerの認証情報と登録キー
- Confidentialアプリのシークレット

**暗号化しないデータ:** Hubが検索、並べ替え、照合に使う値です。

- ユーザー名、表示名、メールアドレス、連携済みプロバイダーでの識別情報
- ID、時刻、カウンター、Workerの公開鍵
- 現在のレイアウト（各タブの種類・Worker・位置、ファイルタブとアーティファクトタブの表示形式、タイルとウィンドウのサイズ）
- 各タイトルと、共有メモリの各オブジェクトの、IDとバージョン番号。削除した後も、無期限に残ります。

デバイスコード、新しいWorkerを承認するためのコード、未完了のサインインはメモリ上にだけ存在し、Hubを再起動すると失われます。

1回だけ使える2つのシークレットは、ペッパーを使わないダイジェスト（SHA-256）で保存します。アカウントの回復用リンクと、Workerがすでに使用した登録キーです。どちらも長いランダムな値です。

### Worker {#on-a-worker}

| データ | ファイル | 保護 |
| --- | --- | --- |
| 会話、サイドチャット（選択したテキストと、各回答までのステップを含みます）、ターミナルの出力、アーティファクト、worktreeの記録、使用量、SSHマシンの一覧、**すべての**ワークスペースのタイトル、共有メモリ全体 | データディレクトリの`worker.db` | 暗号化されません。このファイルを読み取れるのは、Workerのアカウントだけです（モード`0600`）。 |
| Workerの鍵とHub認証情報 | データディレクトリの`credentials.json` | 暗号化されません。モードは`0600`です。パスワードと同じように扱ってください。 |
| 登録が完了するまでの間の、同じシークレット | 状態ディレクトリの`pending-registration.json` | 暗号化されません。モードは`0600`です。登録が完了したとき、またはHubが登録を拒否したときに、LeapMuxがこのファイルを削除します。 |

Workerは、最後の質問から30日後に[サイドチャット](/docs/agents/side-chats/#find-a-side-chat-again)を削除します。

会話、サイドチャット、ターミナルの出力には、ソースコードやパスワードが含まれることがあります。すべてのWorkerで、OSのディスク暗号化を有効にしてください。すべてのWorkerには、アカウントのすべてのワークスペースのタイトルと、共有メモリ全体も保存されます。詳しくは、「[共有メモリとタイトルの保存場所](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)」を参照してください。

LeapMuxがSSH経由でWorkerを起動したマシンは、同じファイルを`~/.local/share/leapmux/ssh-worker/`の下に保存します。SSHマシンの一覧に含まれるのは、アドレス、オプション、鍵ファイルのパスです。秘密鍵、パスフレーズ、パスワードが含まれることはありません。

### 手元のコンピューター {#on-your-computer}

| データ | 場所 | 保護 |
| --- | --- | --- |
| `leapmux`コマンドのサインイン情報 | [コマンドの状態ディレクトリ](/docs/reference/cli-reference/)に、Hubごとに1ファイル | 暗号化されません。モードは`0600`です。パスワードと同じように扱ってください。 |
| LeapMux Desktopで保存を選択したSSHのパスワードとパスフレーズ | OSのパスワードストア（macOSのキーチェーン、Windowsの資格情報マネージャー、LinuxのSecret Service） | OSによって保護されます。こうしたストアがない場合、LeapMuxは何も保存しません。 |
| `leapmux`コマンドがHubなしで使うSSHマシン | [コマンドの設定ディレクトリ](/docs/reference/cli-reference/)の`ssh-hosts.json` | 暗号化されません。モードは`0600`です。鍵やパスワードは含まれません。 |
| LeapMux Desktopの設定と、保存したSSHパスワードのインデックス | モード`0600`の2つのJSONファイル | 暗号化されません。パスワードも、SSHが入力を求めるときの文も含まれません。 |
| [LeapMux Desktopのログファイル](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | [状態フォルダー](/docs/reference/cli-reference/#files-and-directories)の`desktop/logs`フォルダー | 暗号化されません。モードは`0600`です。LeapMuxは、パスワード、トークン、チャットの本文をログに書き込みません。 |

### ブラウザー {#in-the-browser}

WebブラウザーとLeapMux Desktopは、アプリをすばやく開けるようにデータを保持します。このデータは暗号化されません。データはアカウントごとに分かれています。

| データ | 使用しない場合の保持期間 |
| --- | --- |
| 表示したメッセージとコード | 7日間、またはセッションが終了するか、別のアカウントでサインインするまで |
| 入力したまま送信していないメッセージ | 7日間 |
| タブとワークスペースのタイトル、ワークスペースのリポジトリ、閉じたタブ、新しいタブの下書き、Workerの名前、開いたフォルダー、使用量の数値 | 30日間 |
| Workerの鍵と、このブラウザーの設定 | 1年間 |

セッションが終了するか、別のアカウントでサインインすると、LeapMuxは、表示したメッセージとコードを削除します。ほかの項目は、保持期間が過ぎるまで残ります。LeapMuxがデータを削除できるのは、LeapMuxが開いている間だけです。そのため、二度とLeapMuxを開かないブラウザーでは、すべてのデータがこの期間を過ぎても残ります。

### サインアウトするときにデータを削除する {#delete-the-data-when-you-log-out}

**Log Out…**\ を選択すると、LeapMuxは、残るデータをどうするかを尋ねます。共用のコンピューターから離れる前に、**Also delete this data from this browser**をオンにしてください。LeapMux Desktopでは、チェックボックスの名前は**Also delete this data from this app**です。

- **LeapMuxが削除するもの:** 表にある自分のアカウントのすべての項目です。ただし、最後の行は除きます。送信していないメッセージは、元に戻せません。
- **残るもの:** Workerの鍵と、このブラウザーの設定です。Workerの鍵が残るのは、次回の接続を保護するためです。チェックアウトのピン留めまたはその解除を、Hubがまだ確認していない場合は、その変更も残ります。ほかのアカウントのデータと、ほかのHubのデータは変わりません。
- **このブラウザーのほかのタブ:** 同じアカウントでLeapMuxを開いているタブも、すべてサインアウトし、データを削除します。
- **削除に失敗した場合:** その場合でも、LeapMuxはサインアウトを行います。データがまだ残っていることは、メッセージで通知されます。

**Don't ask again**をオンにすると、LeapMuxは、このデバイスでの以降のすべてのサインアウトに、同じ選択を適用します。変更するには、**Preferences → Advanced → When you log out**を開いてください。

LeapMuxが尋ねるのは、ユーザーが自分でサインアウトを選択したときだけです。セッションの有効期限が切れた場合や、別のデバイスからセッションを終了した場合に削除されるのは、表示したメッセージとコードだけです。

Workerの鍵と設定も削除するには、ブラウザーでHubのサイトデータを消去してください。LeapMux Desktopの場合は、「[削除する](/docs/getting-started/installation/#remove)」に記載されている、ウィンドウのフォルダーを削除してください。

## Hubの鍵ファイル {#the-key-file-of-the-hub}

`encryption.key`は、2種類のシークレットが入ったテキストファイルです。

- **暗号化鍵:** それぞれにバージョン番号があります。Hubは、最も大きいバージョンの鍵で新しいデータを暗号化します。古いバージョンの鍵は、古いデータを読み取るために保持します。
- **ペッパー:** 認証情報のすべてのダイジェストに使う、1つのシークレットです。

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Hubは、初回の起動時に、このファイルをデータディレクトリにモード`0600`で作成します。SoloモードとDevモードでは、データディレクトリの中の`hub/`ディレクトリです。ファイルを別の場所に保存するには、設定ファイルで`encryption_key_path`を設定します。環境変数`LEAPMUX_HUB_ENCRYPTION_KEY_PATH`でも同じことができ、`leapmux daemon hub`では`--encryption-key-path`フラグも使えます。設定ファイルの使用をお勧めします。[回復用のコマンド](/docs/self-hosting/recover/)は設定ファイルを読み取りますが、このフラグには対応していないためです。

{{< callout type="warning" >}}
`encryption.key`とデータベースの両方を持つ人は、Hubが暗号化したすべてのデータを読み取れます。`encryption.key`を失うと、そのデータは永久に失われます。両方のコピーを一緒に、安全な場所に保管してください。コマンドについては、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」を参照してください。
{{< /callout >}}

LeapMuxは、XChaCha20-Poly1305で暗号化します。暗号化された値はそれぞれのテーブル、列、行に結び付けられているため、データベース内の別の場所に移すと必ず検出されます。

## 暗号化鍵をローテーションする {#rotate-the-encryption-key}

セキュリティ規則で定められている場合や、このファイルを読み取れる立場にあった人がチームを離れる場合は、鍵をローテーションしてください。ユーザーへの影響は、2回の短い再起動だけです。セッション、Worker、認証情報は引き続き有効です。ただし、ローテーション前のデータベースのコピーは、すべて古い鍵で読み取れるままです。

コマンドは、Hubのホスト上で、Hubを実行しているアカウントとして実行してください。それぞれの`leapmux recover`コマンドに`--config`または`--data-dir`を付ける必要があるかどうかは、「[Hubを選択する](/docs/self-hosting/recover/#select-the-hub)」で確認できます。Soloモードでは必ず`--data-dir`を付け、再起動には`leapmux daemon solo restart`を使うか、LeapMux Desktopを終了して開き直してください。

{{% steps %}}

### アクティブな鍵の新しいバージョンを生成する {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

このコマンドは、`Added encryption key version 2.`のように、新しいバージョン番号を出力します。

### Hubを再起動する {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Hubが鍵ファイルを読み込むのは、起動時だけです。この手順を省略しないでください。次の手順を先に行うと、動作中のHubは、次の手順で書き込まれるデータを読み取れません。その場合、Hubを再起動するまでリクエストが失敗します。

### 既存の保存済みの行を再暗号化する {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

このコマンドは、古いバージョンの鍵で暗号化されたすべてのデータを、新しいバージョンに移行します。途中で停止した場合は、もう一度実行してください。残りの部分から続行します。

### 廃止した鍵のバージョンを削除する（省略可） {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

まだデータの保護に使われているバージョンは、このコマンドでは削除できません。古いバックアップには引き続き古い鍵が必要なため、そのバックアップの`encryption.key`は、対応するデータベースと一緒に保管してください。

{{% /steps %}}

## すべての認証情報を一度に失効させる {#end-every-credential-at-once}

`encryption.key`またはデータベースが誰かにコピーされた可能性がある場合は、ペッパーをローテーションしてください。すべてのダイジェストが無効になるため、すべての認証情報が失効します。

{{< callout type="warning" >}}
この操作は元に戻せません。再起動すると、すべてのブラウザーがサインアウトされ、すべてのWorkerが拒否され、アプリの認証情報、委任トークン、アプリのシークレット、登録キーがすべて無効になります。
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

その後、次の手順ですべてを使える状態に戻します。

1. ブラウザーと`leapmux auth login`でサインインし直し、ユーザーにも同じ操作を依頼します。パスワードとパスキーは引き続き使えます。
2. 各Workerを登録し直します。`leapmux admin worker deregister <worker>`で古い登録を削除し、Workerを停止します。アカウントのマシンがこの1台だけの場合は、`--remove-only-copy`を追加します。ワークスペースのタイトルと共有メモリは、マシンを登録し直すと元に戻るため、そのマシンの`worker.db`は残しておきます。`credentials.json`を削除し、[もう一度登録します](/docs/machines/outbound-worker/)。Workerには新しいIDが割り当てられます。SoloモードとLeapMux DesktopのWorkerでは、この処理が自動的に行われます。
3. [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script)で、スクリプト用の新しいトークンを発行します。
4. Confidentialアプリは、シークレットが無効になっているため、それぞれ登録し直します。

鍵ファイルが誰かにコピーされた可能性がある場合は、[暗号化鍵のローテーション](#rotate-the-encryption-key)も行ってください。ペッパーを新しくしても、古い暗号化鍵で読み取れるデータは変わりません。

## 鍵ファイルを失った場合 {#if-you-lost-the-key-file}

データベースに暗号化されたデータがすでにある場合、鍵がないか、鍵が誤っていると、Hubが起動することはありません。また、そのようなデータベースに対して、Hubが新しい鍵ファイルを作成することもありません。表示されるメッセージと対処については、「[サインインとデータの問題を解決する](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)」を参照してください。

- **バックアップがある場合:** 同じバックアップから、`encryption.key`とデータベースを復元してください。
- **鍵のコピーがない場合:** 暗号化されたデータは失われています。古いデータベースを別の場所に移し、空のデータベースでHubを起動し、アカウントを作成し直して、各Workerを登録し直してください。

## 関連ページ {#related}

- [アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/): バックアップと復元のコマンドを説明します。
- [アクセスを回復する](/docs/self-hosting/recover/): すべてのオフラインコマンドと、コマンドがHubを見つける方法を説明します。
- [アクセス権を取り消す](/docs/security/end-access/): すべてではなく、1つの認証情報だけを失効させる方法を説明します。
