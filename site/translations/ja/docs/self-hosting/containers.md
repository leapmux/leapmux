---
title: "コンテナーで実行する"
description: "DockerまたはComposeでLeapMuxのHubやWorkerを実行する方法を説明します。管理者の作成、コーディングエージェントの追加、データの保持、実行ユーザーの設定を扱います。"
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

このページでは、[Hub、Worker、またはその両方](/docs/self-hosting/run-modes/)をコンテナーで実行する方法を説明します。イメージ`{{< container-image >}}`は公開されていて、x64とARM64に対応しています。

最初に、次の点を確認してください。

- **イメージには、コーディングエージェントが含まれていません。** Workerを実行するコンテナーには、エージェントを追加した[独自のイメージ](#add-a-coding-agent)が必要です。
- **新しいHubを最初に開いた人が、そのHubの管理者になります。** そのため、以下の手順では、Hubを起動する前に管理者を作成します。
- **残す必要があるデータは、すべてボリュームに保存されます。** データベース、鍵、エージェントのサインイン情報が該当します。ボリュームがないと、新しいコンテナーは空の状態で起動します。

## Hubを実行する {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. 管理者を作成します。`alice`は実際のユーザー名に置き換えます。コマンドを実行すると、パスワードの入力を求められ、`Created administrator "alice"`と出力されます。

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. 同じボリュームを使ってHubを起動します。

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. ファイル`compose.yaml`を作成します。

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. 管理者を作成します。`alice`は実際のユーザー名に置き換えます。コマンドを実行すると、パスワードの入力を求められます。

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Hubを起動します。

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

その後、同じマシンで`http://localhost:4327`を開き、サインインしてください。オプションで`127.0.0.1`を指定しているため、ほかのマシンからはこのポートに接続できません。ほかのマシンからHubに接続するには、`127.0.0.1`はそのままにして、HTTPS対応の[リバースプロキシ](/docs/self-hosting/reverse-proxy/)をHubの前段に置いてください。この場合、Hubにはプロキシのアドレスが[Dockerネットワークのアドレス](/docs/self-hosting/reverse-proxy/#other-setups)として見えるため、そのアドレスを信頼するように設定する必要があります。

オプション`--stop-timeout 180`は、LeapMuxがデータを保存するための時間を3分間確保します。デフォルトでは、Dockerは10秒後にコンテナーを強制終了します。

## コーディングエージェントを追加する {#add-a-coding-agent}

Workerは、自身のコンテナー内で見つけたエージェントを起動します。そのため、公式イメージのlauncherには「No agents available」（利用できるエージェントがありません）と表示されます。使用するエージェントを追加したイメージをビルドしてください。次の`Dockerfile`は、Codexを追加します。

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- プロジェクトのコンパイラーとツールも、同じ方法で追加します。
- プログラムは、この例の`npm install -g`のように、システムディレクトリにインストールしてください。ホームディレクトリにはボリュームがマウントされるため、そこにあるプログラムは、新しいイメージを使っても更新されません。
- 最後の行は残してください。この行があれば、LeapMuxとエージェントが`root`として動作することはありません。
- Alpine Linuxに対応していないエージェントには、`{{< container-image ubuntu >}}`と`apt-get`が必要です。

## HubとWorkerを一緒に実行する {#run-a-hub-and-a-worker-together}

`dev`モードでは、1つのコンテナーで両方を実行します。アカウントとサインインも使えます。前のセクションのイメージ`my-leapmux`を使用してください。

1. 管理者を作成します。このモードでは、Hubはデータを`dev/hub`に保存します。

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. コンテナーを起動します。

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. `http://localhost:4327`を開き、サインインします。ターミナルタブを開き、そこでエージェントにサインインします（例: `codex login --device-auth`）。このサインイン情報は、ボリュームに保存されます。

`dev`では、アドレスを開けるすべての人がアカウントを作成できます。これを防ぐには、**Preferences → Administration → Sign-Up & Access**で**Open sign-up**をオフにしてください。

コンテナーでは`solo`モードを使わないでください。このモードはコンテナー内の`127.0.0.1`で待ち受けるため、公開したポートは応答しません。

## Workerを実行する {#run-a-worker}

WorkerはHubに接続する側なので、コンテナーはポートを公開しません。

1. LeapMuxの**Workers**セクションで、**+**\ をクリックします。登録キーが表示されるため、ダイアログは開いたままにします。
2. 一時的なコンテナーでWorkerを登録します。アドレスとキーは、ダイアログからコピーします。

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. 同じボリュームを使ってWorkerを起動します。

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

Workerが、緑色の点とともに**Workers**セクションに表示されます。

## イメージを選ぶ {#choose-an-image}

| イメージ | 内容 |
| --- | --- |
| `{{< container-image >}}` | Alpine LinuxとGit、Bash、Zsh |
| `{{< container-image ubuntu >}}` | Ubuntuと、上記のイメージと同じツール |
| `{{< container-image browser >}}` | Alpine Linuxとブラウザー（サイズは約1 GB増加） |
| `{{< container-image ubuntu-browser >}}` | Ubuntuとブラウザー（サイズは約1 GB増加） |

- **ブラウザータブを使う場合:** Workerには、ブラウザーを含むイメージを使用してください。通常のコンテナーではブラウザーのサンドボックスを使えないため、このイメージはサンドボックスなしでブラウザーを実行します。その場合、有害なページがコンテナー内で`leapmux`アカウントの権限で動作するおそれがあります。「[Workerのブラウザー対応](/docs/self-hosting/worker-browser/)」を参照してください。
- **`dev`:** 開発ブランチの最新ビルドです。頻繁に変更されます。
- **安定版:** `latest`、`<version>`、`<major>`のタグも付きます。表にあるほかのイメージを使う場合は、`latest-ubuntu`のように、そのイメージの接尾辞を付けてください。本番環境では、自分で選んだときにだけアップグレードされるように、`<version>`タグを使用してください。最初の安定版がリリースされるまでは、`dev`だけが存在します。

## コンテナーを設定する {#configure-the-container}

環境変数`LEAPMUX_MODE`は必須です。値は`hub`、`worker`、`dev`のいずれかです。ほかのオプションとファイルは、すべてホストで実行する場合と同じです。オプションは、次のいずれかの方法で設定します。

- **環境変数:** たとえば、`-e LEAPMUX_HUB_LOG_LEVEL=debug`のように指定します。接頭辞は、`hub`と`dev`では`LEAPMUX_HUB_`、`worker`では`LEAPMUX_WORKER_`です。`storage`のオプションは、環境変数では設定できません。
- **設定ファイル:** たとえば、ボリューム内の`/home/leapmux/.config/leapmux/hub/hub.yaml`に記述します。外部のデータベースのアドレスを指定するには、設定ファイルを使用してください。

ホストの設定ファイルを使うには、次のオプションを`docker run`に追加します。

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
外部のデータベースを使う場合は、`create-admin`に`--config /home/leapmux/.config/leapmux/hub/hub.yaml`を追加し、そのコンテナーにも同じ設定ファイルを渡してください。設定ファイルがないと、コマンドはSQLiteファイルにアカウントを作成します。その結果、Hubには管理者がいない状態になり、最初にHubを開いた人が管理者になります。
{{< /callout >}}

ボリュームには`encryption.key`ファイルがあるため、外部のデータベースを使う場合もボリュームを保持してください。複数のボリュームに分ける場合は、次の各パスに1つずつマウントします。

| パス | 内容 |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | データベース、暗号化鍵、Workerの識別情報 |
| `/home/leapmux/.local/state/leapmux` | ログ、完了していない登録、ほかのWorkerの鍵 |
| `/home/leapmux/.config/leapmux` | 設定ファイル |
| `/home/leapmux/.cache/leapmux` | LeapMuxが再取得できるダウンロードファイル |

エージェントのサインイン情報は、`/home/leapmux/.codex`など、これらのパスの外に保存されます。Workerの場合は、`/home/leapmux`に1つのボリュームをマウントするほうが簡単です。

## 実行中のコンテナーを操作する {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

LeapMuxの停止、起動、再起動には、Dockerを使ってください。`leapmux daemon <mode> start`、`restart`、`enable`の各コマンドは、オペレーティングシステムのサービスをインストールします。コンテナーには、そのようなサービスの仕組みがありません。

Workerは、アプリの**Restart Worker…**\ を使って再起動できます。ただし、この操作では新しいイメージはインストールされません。コンテナーのアップグレードとバックアップの方法は、「[アップグレード、バックアップ、削除](/docs/self-hosting/upgrade-backup-remove/)」で説明しています。

Kubernetesなどのプログラムは、ポート4327の`/livez`と`/readyz`を確認できます。「[ヘルスチェック用エンドポイント](/docs/self-hosting/configuration-reference/#health-endpoints)」を参照してください。同じ3分間を確保するには、`terminationGracePeriodSeconds: 180`を設定します。

## コンテナーのユーザーを選ぶ {#choose-the-user-of-the-container}

LeapMuxは、UID 1000、GID 1000の`leapmux`アカウントとして動作します。名前付きボリュームを使う場合、必要な作業はありません。

ソースコードなど、ホストのディレクトリをマウントする場合は、コンテナーをどのユーザーで実行するかが重要になります。エージェントが、ユーザーの所有するファイルに書き込む必要があるためです。選択肢は2つあります。

- **ディレクトリの所有者がUID 1000の場合:** そのままマウントします。UID 1000は、ほとんどのLinuxマシンで最初のアカウントです。自分のUIDは`id -u`で確認できます。
- **ディレクトリの所有者が別のUIDの場合:** コンテナーを`root`として起動し、自分のIDをLeapMuxに渡します。LeapMuxは、これらのIDに切り替えてから起動します。

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

2つ目の方法を選ぶ場合は、次の規則を守ってください。

- **そのボリュームを使うすべてのコンテナーに、同じオプションを指定してください。** `create-admin`と`register`を実行する場合も同じです。
- **新しいボリュームで始めてください。** LeapMuxのデータは、作成時のUIDに結び付けられます。別のUIDで実行すると、LeapMuxはそのデータを受け付けません。
- **`docker exec`に`--user leapmux`を追加してください。** このコンテナーでは、`docker exec`が`root`として実行されるためです。
- **読み取り専用のルートファイルシステムを使わないでください。** LeapMuxは、新しいIDを`/etc/passwd`と`/etc/group`に書き込みます。
- **イメージが使っていないUIDを選んでください。** たとえば、65534は`nobody`のUIDです。

`--user 1001:1001`のように、別のUIDを単独で指定しないでください。イメージにはそのアカウントがないため、LeapMuxはホームディレクトリを見つけられず、コンテナーが停止します。

{{< callout type="warning" >}}
`--user root`を指定し、`LEAPMUX_UID`と`LEAPMUX_GID`を指定しないと、LeapMuxとすべてのエージェントが、コンテナー内で`root`として動作します。その場合、マウントしたディレクトリのすべてのファイルを変更できます。エージェントをこの権限で実行することがどうしても必要な場合は、ボリュームを`/root`にマウントしてください。この構成では、LeapMuxがファイルをそこに保存するためです。
{{< /callout >}}

## コンテナーを制限する {#restrict-the-container}

プラットフォームによっては、コンテナーから権限が取り除かれます。その場合、LeapMuxには追加のオプションが必要です。複数の行に該当する場合は、それらを組み合わせてください。

| 使用するもの | 追加で設定するもの |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`。Kubernetesでは`allowPrivilegeEscalation: false`です。 |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000`と`--tmpfs /tmp` |
| `--cap-drop ALL`と、`LEAPMUX_UID`または`LEAPMUX_GID` | `--cap-add`で`CHOWN`、`SETUID`、`SETGID`を追加します。Ubuntuのイメージでは`DAC_READ_SEARCH`も必要です。 |
| `--cap-drop ALL`（LeapMuxを`root`として実行する場合） | `--cap-add CHOWN` |

イメージではユーザーを数値で指定しているため、Kubernetesでは、`runAsUser`がなくても`runAsNonRoot: true`を使えます。

独自のイメージでスクリプトからLeapMuxを起動する場合は、そのスクリプトで`#!/command/with-contenv`を使わないでください。この行は`HOME`を`/root`に戻すため、LeapMuxがファイルを書き込めなくなります。

## 問題が起きた場合 {#if-something-goes-wrong}

まず、`docker logs <container>`を実行してください。メッセージの意味は、「[サービスとコンテナーの問題を解決する](/docs/troubleshooting/services-and-containers/)」で説明しています。

## 関連ページ {#related}

- [本番環境のチェックリスト](/docs/self-hosting/production-checklist/): チームで使うHubに必要なものを確認します。
- [Workerを管理する](/docs/self-hosting/managing-workers/): スクリプトからの登録と、Workerのファイルについて説明しています。
- [設定](/docs/self-hosting/configuration/): オプション、アドレス、データベースについて説明しています。
