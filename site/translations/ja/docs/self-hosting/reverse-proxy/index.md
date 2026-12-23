---
title: "リバースプロキシ"
description: "Caddy、nginx、Traefik、HAProxy、Apacheのいずれかで、LeapMux HubにHTTPSアドレスを設定する方法です。テスト済みの設定ファイル、Hubの設定、確認方法を紹介します。"
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Hub自体は、HTTPSに対応していません。Hubの前段にリバースプロキシを置き、ユーザーとWorkerが`https://hub.example.com`に接続するようにします。このページでは、5種類のプロキシ用に、テスト済みの設定ファイルを紹介します。

プロキシをまだ用意していない場合は、Caddyを使ってください。Caddyは、証明書の取得と更新を自動的に行います。

## 始める前に {#before-you-start}

- **Hubが稼働していて、管理者がいることを確認してください。** 新しいHubを最初に開いた人が、そのHubの管理者になります。Hubを公開する前に、[`leapmux recover create-admin`](/docs/self-hosting/recover/)などで自分のアカウントを作成してください。
- **Hubに管理者がいない間:** Hubが応答するのは、IPアドレス、`localhost`、`listen`オプションに指定したホスト名、またはHubの公開アドレスへのリクエストだけです。それ以外のホスト名へのリクエストには、ステータス`421`を返します。
- **`hub.example.com`のような、Hub専用のホスト名が必要です。** DNSエントリは、サーバーを指している必要があります。`https://example.com/leapmux`のようなパスでは動作しません。
- **サーバーのファイアウォールで、ポート80と443を開いておく必要があります。**

SoloモードのLeapMuxにも、同じ手順を使えます。先に[パスワードを設定](/docs/machines/phone-and-other-devices/)してください。パスワードがないと、最初にアクセスした人がパスワードを設定できてしまいます。

## HTTPSをセットアップする {#set-up-https}

{{% steps %}}

### Hubの待ち受けをループバックに限定する {#bind-the-hub-to-loopback}

プロキシを経由しない限り、Hubに接続できないようにします。Hubの[設定ファイル](/docs/self-hosting/configuration/)に次の内容を追加し、Hubを再起動します。

```yaml
listen:
  - "127.0.0.1:4327"
```

Soloモードでは、これがデフォルトです。

### プロキシを設定する {#configure-the-proxy}

使用するプロキシ用のファイルをコピーします。各ブロックのタイトルは、DebianとUbuntuでのファイルのパスです。`hub.example.com`は、自分のホスト名に置き換えます。

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2以降が必要です。証明書を用意する必要はありません。

{{< config-file file="Caddyfile" lang="caddyfile" >}}

新しいファイルを読み込みます。

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
先に、[Certbot](https://certbot.eff.org/)などで証明書を取得します。このファイルでは、Certbotのパスを使っています。

このファイルには、nginx 1.25.1以降が必要です。Debian 12とUbuntu 24.04のnginxは、それより古いバージョンです。古いバージョンの場合は、`http2 on;`の行を削除し、`listen 443 ssl;`の代わりに`listen 443 ssl http2;`と書きます。

{{< config-file file="nginx.conf" lang="nginx" >}}

新しいファイルを確認し、読み込みます。

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3以降が必要です。1つ目のファイルは、ポートを開きます。

{{< config-file file="traefik.yml" lang="yaml" >}}

2つ目のファイルは、リクエストをHubに送ります。ファイルの末尾にある証明書のパスを変更します。

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Traefikを再起動します。

Traefikは、証明書を自動的に取得することもできます。その場合は、`traefik.yml`で証明書リゾルバーを定義し、ルーターに`tls.certResolver`を設定して、`tls.certificates`を削除します。
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4以降が必要です。先に証明書を取得します。PEMファイルには、証明書チェーン、秘密鍵の順で内容を格納する必要があります。

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

新しいファイルを確認し、読み込みます。

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47以降が必要です。先に、[Certbot](https://certbot.eff.org/)などで証明書を取得します。このファイルでは、Certbotのパスを使っています。

{{< config-file file="apache.conf" lang="apache" >}}

DebianとUbuntuでは、次のコマンドでモジュールとサイトを有効にします。

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### 公開URL、Secure属性付きのCookie、信頼済みプロキシを設定する {#set-the-public-url-secure-cookies-and-trusted-proxies}

`https://hub.example.com`を開き、管理者としてサインインします。左上の**Menu**ボタンをクリックし、**Preferences…**\ を選択します。続いて、**Administration**の下にある3つの設定を、次の順序で変更します。

1. **General**で、**Public base URL**を`https://hub.example.com`に設定します。Hubは、この値をメールと、Workerを登録するコマンドで使います。また、これ以降、HubはこのアドレスでSecure属性付きのCookieを使います。これにより、自分も含めて全員がサインアウトされます。もう一度サインインし、環境設定を開き直します。
2. **General**で、**Secure cookies**をオンにします。これで、Hubは、ほかのすべてのアドレスでもSecure属性付きのCookieを使います。
3. **Network Access**で、**Trusted reverse proxies**を探します。**Add → IP Address or Range**をクリックし、`127.0.0.1`と入力します。同じ方法で`::1`を追加し、**Apply**をクリックします。これで、Hubが各ユーザーの実際のアドレスを認識できるようになります。Hubがコンテナーで動作する場合や、プロキシが別のマシンにある場合は、「[そのほかの構成](#other-setups)」に記載したアドレスを使います。

信頼済みプロキシから設定を始めないでください。この手順を先に行うと、ほかの2つの設定を保存する前に、プロキシを経由してLeapMuxを使っている全員が、自分も含めてサインアウトされます。

これらのページが表示されない場合は、**Unlock Administration…**\ をクリックし、本人確認を行ってください。

{{< screenshot src="preferences-admin" alt="管理用の環境設定のNetwork Accessページ。Trusted reverse proxiesセクション、プロバイダーのアドレス範囲に関する警告、アドレスの例と、Add、Cancel、Applyの各ボタンを表示" caption="Trusted reverse proxiesの下に、プロキシのアドレスを追加します。" >}}

`leapmux`コマンドでも、同じ設定ができます。[管理者権限でのサインイン](/docs/self-hosting/admin-cli/)が必要です。

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

このページの設定ファイルは`X-Forwarded-For`を書き込みます。Hubは、デフォルトでこのヘッダーを読み取ります。プロキシが`Forwarded`を書き込む場合は、信頼済みプロキシを追加する前に、そのヘッダーを選択してください。「[Hubがヘッダーを読み取る方法](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)」を参照してください。

### HTTPSとHTTP/2を確認する {#verify-https-and-http2}

別のコンピューターで、次のコマンドを実行します。コマンドは`2 200`を出力します。これは、WebアプリがHTTP/2で応答していることを示します。

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### プロキシ経由でWorkerを登録して起動する {#register-and-start-a-worker-through-the-proxy}

`--hub https://hub.example.com`を指定して[Workerを登録](/docs/machines/outbound-worker/)し、起動します。Workerが、緑色の点とともに**Workers**セクションに表示されます。そのWorkerでターミナルを開きます。プロンプトが表示されれば、WebSocket接続も動作しています。

{{% /steps %}}

## プロキシに必要な動作 {#what-the-proxy-must-do}

別のプロキシを使う場合や、設定ファイルを変更する場合は、次の規則を守ってください。

- **WebSocket接続を転送してください。** 対象は`/ws/`以下のパスです。リアルタイムの更新、ターミナル、Workerがこの接続を使い、接続は何時間も開いたままになります。
- **通信のない接続は、1分以上経過するまで閉じないでください。** Hubは10秒ごとにpingを送信するため、正常な接続でそれほど長く通信が途絶えることはありません。
- **`Host`ヘッダーを維持してください。** Hubは、WebSocketの`Host`がブラウザーのアドレスと異なる場合、そのWebSocketを拒否します。
- **クライアントから届いた`Forwarded`ヘッダーと`X-Forwarded-*`ヘッダーを削除してください。** そのうえで、実際の接続に基づいて設定し直してください。そうしないと、クライアントが偽のアドレスを送信できてしまいます。
- **最大16 MiBのリクエストを許可してください。** nginxのデフォルトは1 MiBのため、設定ファイルではこの制限を無効にしています。Hubには独自の上限があります。
- **Hubへの接続にはHTTP/1.1を使ってください。** ブラウザーからプロキシへの接続には、HTTP/2を使えます。

## そのほかの構成 {#other-setups}

- **443以外のポートを使う場合:** `https://hub.example.com:8443`のように、`public_url`にポートを追加します。nginxでは、`proxy_set_header Host`の行の`$host`も`$http_host`に置き換えます。`$host`にはポートが含まれないためです。
- **プロキシが別のマシンにある場合:** Hubがプライベートアドレスで待ち受けるように設定し、そのアドレスをプロキシの設定ファイルに書き込みます。プロキシのアドレスを、信頼済みプロキシに追加します。両者の間の接続は暗号化されないため、プライベートネットワークを使ってください。
- **Hubがコンテナーで動作する場合:** Hubの`listen`オプションは変更せず、`-p 127.0.0.1:4327:4327`でポートを公開します。Hubからは、Dockerネットワークのゲートウェイがプロキシに見えます。`172.17.0.1`など、そのアドレスを信頼するように設定します。アドレスは、`docker network inspect bridge`コマンドの出力に`Gateway`として表示されます。Composeの場合は、代わりにネットワーク`<project>_default`を調べます。
- **プロキシの前段にCloudflareまたはCloudFrontがある場合:** プロバイダーのアドレスを信頼する前に、「[信頼済みリバースプロキシ](/docs/self-hosting/configuration/#trusted-reverse-proxies)」を読んでください。

## 問題が起きた場合 {#if-something-goes-wrong}

- **ページは読み込まれるが、ターミナルとリアルタイムの更新が動作しない場合:** 「[ページは読み込まれるが、ターミナルが接続されない](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect)」を参照してください。
- **Workerが接続と切断を繰り返す場合:** 「[マシンがオフラインと表示される](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)」を参照してください。
- **何度もサインインを求められる場合:** 「[プロキシの背後で何度もサインインを求められる](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy)」を参照してください。

## 関連ページ {#related}

- [自分のサーバーでHubを運用する](/docs/guides/host-a-hub/): 初期状態のサーバーから始めて、2つのWorkerを用意するまでの全手順です。
- [本番環境のチェックリスト](/docs/self-hosting/production-checklist/): チームで使うHubに、HTTPS以外に必要なものを確認します。
- [ヘルスチェック用エンドポイント](/docs/self-hosting/configuration-reference/#health-endpoints): ロードバランサーや稼働監視で使うパスです。
