---
title: "反向代理"
description: "使用 Caddy、nginx、Traefik、HAProxy 或 Apache 為 LeapMux Hub 提供 HTTPS 位址：經過測試的設定檔、Hub 的設定與檢查方式。"
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Hub 本身不提供 HTTPS。請在 Hub 前方設置反向代理，讓使用者與 Worker 連線至 `https://hub.example.com`。本頁提供 5 種代理伺服器的設定檔，皆經過測試。

如果您還沒有代理伺服器，請使用 Caddy。Caddy 會自動取得並更新憑證。

## 開始之前 {#before-you-start}

- **Hub 正在執行，且已有管理員。**\ 第一個開啟新 Hub 的人會成為該 Hub 的管理員。讓其他人能夠存取 Hub 之前，請先建立您的帳號，例如使用 [`leapmux recover create-admin`](/docs/self-hosting/recover/)。
- **在 Hub 有管理員之前，**\ Hub 只會在 IP 位址、`localhost`、其 `listen` 選項中的主機名稱，以及其公開位址上回應。對於其他所有主機名稱，Hub 會回應狀態 `421`。
- **Hub 有自己的主機名稱，**\ 例如 `hub.example.com`，且 DNS 記錄指向您的伺服器。無法使用 `https://example.com/leapmux` 之類的路徑。
- **連接埠 80 與 443** 已在伺服器的防火牆中開放。

對於 Solo 模式的 LeapMux，步驟也相同。請先[設定密碼](/docs/machines/phone-and-other-devices/)。如果沒有密碼，第一位造訪者就可以設定密碼。

## 設定 HTTPS {#set-up-https}

{{% steps %}}

### 將 Hub 繫結至 loopback {#bind-the-hub-to-loopback}

任何人都不應繞過代理伺服器存取 Hub。請將下列內容寫入 Hub 的[設定檔](/docs/self-hosting/configuration/)，然後重新啟動 Hub：

```yaml
listen:
  - "127.0.0.1:4327"
```

在 Solo 模式下，這是預設值。

### 設定代理伺服器 {#configure-the-proxy}

複製適用於您的代理伺服器的檔案。每個區塊的標題是該檔案在 Debian 與 Ubuntu 上的路徑。請將 `hub.example.com` 替換為您的主機名稱。

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 或更新版本。您不需要憑證。

{{< config-file file="Caddyfile" lang="caddyfile" >}}

載入新檔案：

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
請先取得憑證，例如使用 [Certbot](https://certbot.eff.org/)。此檔案使用 Certbot 的路徑。

此檔案需要 nginx 1.25.1 或更新版本。Debian 12 與 Ubuntu 24.04 的版本較舊。對於較舊的版本，請刪除 `http2 on;` 這一行，並將 `listen 443 ssl;` 改寫為 `listen 443 ssl http2;`。

{{< config-file file="nginx.conf" lang="nginx" >}}

檢查並載入新檔案：

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 或更新版本。第一個檔案會開放連接埠：

{{< config-file file="traefik.yml" lang="yaml" >}}

第二個檔案會將請求傳送至 Hub。請變更檔案結尾處的憑證路徑：

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

重新啟動 Traefik。

Traefik 也可以自行取得憑證。請在 `traefik.yml` 中定義憑證解析器（certificate resolver），在 router 上設定 `tls.certResolver`，並移除 `tls.certificates`。
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 或更新版本。請先取得憑證。PEM 檔案必須依序包含憑證鏈與私密金鑰。

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

檢查並載入新檔案：

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 或更新版本。請先取得憑證，例如使用 [Certbot](https://certbot.eff.org/)。此檔案使用 Certbot 的路徑。

{{< config-file file="apache.conf" lang="apache" >}}

在 Debian 與 Ubuntu 上啟用模組與網站：

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### 設定公開 URL、安全 cookie 與受信任的代理伺服器 {#set-the-public-url-secure-cookies-and-trusted-proxies}

開啟 `https://hub.example.com`，並以管理員身分登入。按一下左上角的 **Menu** 按鈕，然後選取 **Preferences…**。接著依照下列順序變更 **Administration** 下方的 3 項設定：

1. 在 **General** 中，將 **Public base URL** 設為 `https://hub.example.com`。Hub 會在電子郵件與註冊 Worker 的命令中使用此 URL。從此時起，Hub 也會在此位址使用安全 cookie。這會將所有人登出，包括您自己。請重新登入，並再次開啟偏好設定。
2. 在 **General** 中，啟用 **Secure cookies**。此後，Hub 也會在其他所有位址使用安全 cookie。
3. 在 **Network Access** 中，找到 **Trusted reverse proxies**。按一下 **Add → IP Address or Range**，並輸入 `127.0.0.1`。以相同的方式新增 `::1`，然後按一下 **Apply**。此後，Hub 就能得知每位使用者的真實位址。如果 Hub 在容器中執行，或代理伺服器位於其他機器上，請使用[其他部署方式](#other-setups)中的位址。

請勿從受信任的代理伺服器開始設定。否則，該步驟會在其他兩項設定儲存之前，將所有透過代理伺服器使用 LeapMux 的人登出，包括您自己。

如果沒有看到這些頁面，請按一下 **Unlock Administration…**，然後驗證您的身分。

{{< screenshot src="preferences-admin" alt="管理偏好設定的 Network Access 頁面，其中有 Trusted reverse proxies 區段、關於提供者 IP 位址範圍的警告、位址範例，以及 Add、Cancel 與 Apply 按鈕" caption="在 Trusted reverse proxies 下方新增您的代理伺服器位址。" >}}

您也可以使用 `leapmux` 命令執行相同的操作。這需要[以管理員權限登入](/docs/self-hosting/admin-cli/)：

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

本頁的設定檔會寫入 `X-Forwarded-For`，也就是 Hub 預設讀取的標頭。如果您的代理伺服器寫入的是 `Forwarded`，請先選取該標頭，再新增受信任的代理伺服器。請參閱 [Hub 如何讀取標頭](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)。

### 驗證 HTTPS 與 HTTP/2 {#verify-https-and-http2}

請在另一台電腦上執行下列命令。命令會顯示 `2 200`，表示網頁應用程式透過 HTTP/2 回應。

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### 透過代理伺服器註冊並啟動 Worker {#register-and-start-a-worker-through-the-proxy}

使用 `--hub https://hub.example.com` [註冊 Worker](/docs/machines/outbound-worker/)，然後啟動。該 Worker 會出現在 **Workers** 區段中，並顯示綠點。在該 Worker 上開啟終端機。如果看到 shell 提示字元，表示 WebSocket 連線也正常運作。

{{% /steps %}}

## 代理伺服器必須符合的要求 {#what-the-proxy-must-do}

如果您使用其他代理伺服器，或變更設定檔，請遵守下列規則：

- **轉送 WebSocket 連線，**\ 也就是 `/ws/` 之下的連線。即時更新、終端機與 Worker 都使用這些連線，且連線會持續開啟數小時。
- **至少等待 1 分鐘，**\ 再關閉沒有流量的連線。Hub 每 10 秒會傳送一次 ping，因此正常的連線絕不會這麼久沒有流量。
- **保留 `Host` 標頭。**\ 如果 WebSocket 的 `Host` 與瀏覽器中的位址不同，Hub 會拒絕該 WebSocket。
- **移除來自用戶端的 `Forwarded` 與 `X-Forwarded-*` 標頭，**\ 並根據實際的連線重新設定。否則，用戶端可以傳送假的位址。
- **允許最大 16 MiB 的請求。**\ nginx 的預設值為 1 MiB，因此本頁的設定檔會停用該限制。Hub 有自己的限制。
- **使用 HTTP/1.1 連線至 Hub。**\ 瀏覽器可以使用 HTTP/2 連線至代理伺服器。

## 其他部署方式 {#other-setups}

- **使用 443 以外的連接埠：**\ 在 `public_url` 中加入連接埠，例如 `https://hub.example.com:8443`。對於 nginx，還要在 `proxy_set_header Host` 這一行中，將 `$host` 替換為 `$http_host`，因為 `$host` 不包含連接埠。
- **代理伺服器位於其他機器上：**\ 讓 Hub 在私人位址上接聽，並將此位址寫入代理伺服器的設定檔。將代理伺服器的位址加入受信任的代理伺服器清單。兩者之間的連線未加密，因此請使用私人網路。
- **Hub 在容器中執行：**\ 請勿變更 Hub 的 `listen` 選項，並使用 `-p 127.0.0.1:4327:4327` 發布連接埠。Hub 會將 Docker 網路的閘道視為代理伺服器。請信任該位址，例如 `172.17.0.1`。命令 `docker network inspect bridge` 會將該位址顯示為 `Gateway`。使用 Compose 時，請改為檢查網路 `<project>_default`。
- **您的代理伺服器前方有 Cloudflare 或 CloudFront：**\ 在信任提供者的位址之前，請先閱讀[受信任的代理伺服器](/docs/self-hosting/configuration/#trusted-reverse-proxies)。

## 如果發生問題 {#if-something-goes-wrong}

- **頁面可以載入，但終端機與即時更新無法運作：**\ 請參閱[頁面可以載入，但終端機無法連線](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect)。
- **Worker 反覆連線又中斷連線：**\ 請參閱[機器顯示離線](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)。
- **您必須反覆重新登入：**\ 請參閱[在代理伺服器後方必須反覆登入](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy)。

## 相關頁面 {#related}

- [在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)：從空白的伺服器到兩個 Worker 的完整過程。
- [正式環境檢查清單](/docs/self-hosting/production-checklist/)：除了 HTTPS 以外，供團隊使用的 Hub 還需要符合的條件。
- [健康檢查端點](/docs/self-hosting/configuration-reference/#health-endpoints)：供負載平衡器或運作狀態檢查使用的路徑。
