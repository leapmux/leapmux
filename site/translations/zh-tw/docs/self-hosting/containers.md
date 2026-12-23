---
title: "在容器中執行"
description: "使用 Docker 或 Compose 執行 LeapMux Hub 或 Worker：先建立管理員、在映像檔中加入程式開發代理程式、保留資料，以及設定使用者。"
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

本頁說明如何在容器中執行 [Hub、Worker 或兩者](/docs/self-hosting/run-modes/)。映像檔公開提供，支援 x64 與 ARM64：`{{< container-image >}}`。

請先了解下列事項：

- **映像檔不包含任何程式開發代理程式。**\ 執行 Worker 的容器需要[您自己的映像檔](#add-a-coding-agent)，並在其中加入代理程式。
- **第一個開啟新 Hub 的人會成為該 Hub 的管理員。**\ 因此，下列步驟會先建立管理員，再啟動 Hub。
- **所有必須保留的內容都存放在磁碟區（volume）中：**\ 資料庫、金鑰，以及代理程式的登入資訊。如果沒有磁碟區，新的容器啟動時不會有任何資料。

## 執行 Hub {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. 建立管理員。請替換 `alice`。此命令會要求輸入密碼，並顯示 `Created administrator "alice"`：

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. 使用相同的磁碟區啟動 Hub：

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. 建立檔案 `compose.yaml`：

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

2. 建立管理員。請替換 `alice`。此命令會要求輸入密碼：

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. 啟動 Hub：

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

接著在同一台機器上開啟 `http://localhost:4327` 並登入。選項中的位址 `127.0.0.1` 會讓其他機器無法存取該連接埠。若要從其他機器存取 Hub，請在 Hub 前方設置提供 HTTPS 的[反向代理](/docs/self-hosting/reverse-proxy/)，並保留 `127.0.0.1`。此時，Hub 看到的代理伺服器位址會是 [Docker 網路的位址](/docs/self-hosting/reverse-proxy/#other-setups)，您必須信任該位址。

選項 `--stop-timeout 180` 讓 LeapMux 有 3 分鐘的時間儲存資料。Docker 預設會在 10 秒後強制結束容器。

## 加入程式開發代理程式 {#add-a-coding-agent}

Worker 會啟動在其所在容器中找到的代理程式。因此，在官方映像檔中，launcher 會顯示「No agents available」（沒有可用的代理程式）。請建置一個加入您的代理程式的映像檔。下列 `Dockerfile` 會加入 Codex：

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- 以相同的方式加入您的專案所需的編譯器與工具。
- 將程式安裝到系統目錄，如同此處的 `npm install -g`。磁碟區會覆蓋家目錄，因此新的映像檔無法更新家目錄中的程式。
- 保留最後一行。如此一來，LeapMux 與代理程式就不會以 `root` 執行。
- 不支援 Alpine Linux 的代理程式需要使用 `{{< container-image ubuntu >}}` 與 `apt-get`。

## 同時執行 Hub 與 Worker {#run-a-hub-and-a-worker-together}

`dev` 模式會在一個容器中同時執行兩者，並具備帳號與登入功能。請使用上一個區段的映像檔 `my-leapmux`。

1. 建立管理員。在此模式下，Hub 的資料存放在 `dev/hub`：

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. 啟動容器：

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. 開啟 `http://localhost:4327` 並登入。開啟終端機分頁，並在其中登入您的代理程式，例如使用 `codex login --device-auth`。磁碟區會保留此登入資訊。

在 `dev` 模式下，任何能開啟該位址的人都可以建立帳號。若要防止這種情況，請在 **Preferences → Administration → Sign-Up & Access** 中停用 **Open sign-up**。

請勿在容器中使用 `solo` 模式。此模式會在容器內的 `127.0.0.1` 上接聽，因此已發布的連接埠不會有回應。

## 執行 Worker {#run-a-worker}

Worker 會主動連線至您的 Hub，因此其容器不會發布任何連接埠。

1. 在 LeapMux 中，按一下 **Workers** 區段中的 **+**。請讓對話方塊保持開啟，因為其中包含註冊金鑰。
2. 在臨時容器中註冊 Worker。從對話方塊複製位址與金鑰：

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. 使用相同的磁碟區啟動 Worker：

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

Worker 會出現在 **Workers** 區段中，並顯示綠點。

## 選擇映像檔 {#choose-an-image}

| 映像檔 | 內容 |
| --- | --- |
| `{{< container-image >}}` | 含有 Git、Bash 與 Zsh 的 Alpine Linux |
| `{{< container-image ubuntu >}}` | 含有相同工具的 Ubuntu |
| `{{< container-image browser >}}` | 含有瀏覽器的 Alpine Linux，大約多 1 GB |
| `{{< container-image ubuntu-browser >}}` | 含有瀏覽器的 Ubuntu，大約多 1 GB |

- **若要使用瀏覽器分頁，**\ 請在 Worker 上使用含有瀏覽器的映像檔。該映像檔執行瀏覽器時不使用瀏覽器的沙盒，因為一般的容器無法使用該沙盒。有害的頁面因此可以在容器中以 `leapmux` 帳號執行操作。請參閱 [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)。
- **`dev`** 是開發分支的最新組建版本，經常變更。
- **穩定版**另外還有 `latest`、`<version>` 與 `<major>` 標籤。若要使用表格中的其他映像檔，請加上該映像檔的尾碼，例如 `latest-ubuntu`。在正式環境中，請使用 `<version>` 標籤，這樣只有在您選擇升級時才會升級。在第一個穩定版發行之前，只有 `dev`。

## 設定容器 {#configure-the-container}

變數 `LEAPMUX_MODE` 為必要項目，值為 `hub`、`worker` 或 `dev`。其他所有選項與檔案都與在主機上相同。請以下列其中一種方式設定選項：

- **使用變數：**\ 例如 `-e LEAPMUX_HUB_LOG_LEVEL=debug`。`hub` 與 `dev` 的前置詞為 `LEAPMUX_HUB_`，`worker` 的前置詞為 `LEAPMUX_WORKER_`。變數無法設定 `storage` 選項。
- **使用設定檔：**\ 例如磁碟區中的 `/home/leapmux/.config/leapmux/hub/hub.yaml`。外部資料庫的位址請使用設定檔設定。

若要使用主機上的設定檔，請在 `docker run` 中加入此選項：

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
使用外部資料庫時，請在 `create-admin` 中加入 `--config /home/leapmux/.config/leapmux/hub/hub.yaml`，並為該容器提供相同的設定檔。如果沒有設定檔，此命令會在 SQLite 檔案中建立帳號。Hub 因此沒有管理員，而第一個開啟 Hub 的人會成為管理員。
{{< /callout >}}

使用外部資料庫時也請保留磁碟區，因為其中存放檔案 `encryption.key`。如果您偏好使用多個磁碟區，請在下列每個路徑各掛載一個：

| 路徑 | 內容 |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | 資料庫、加密金鑰，以及 Worker 的身分 |
| `/home/leapmux/.local/state/leapmux` | 記錄檔、未完成的註冊，以及其他 Worker 的金鑰 |
| `/home/leapmux/.config/leapmux` | 設定檔 |
| `/home/leapmux/.cache/leapmux` | LeapMux 可以重新下載的檔案 |

代理程式的登入資訊不在這些路徑中，而是位於其他目錄，例如 `/home/leapmux/.codex`。對於 Worker，在 `/home/leapmux` 掛載單一磁碟區較為簡單。

## 操作執行中的容器 {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

請使用 Docker 停止、啟動與重新啟動 LeapMux。命令 `leapmux daemon <mode> start`、`restart` 與 `enable` 會安裝作業系統的服務，而容器中沒有這種服務。

您可以在應用程式中使用 **Restart Worker…**\ 重新啟動 Worker。這項操作不會安裝新的映像檔。如需升級與備份容器的方式，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

Kubernetes 等程式可以檢查連接埠 4327 上的 `/livez` 與 `/readyz`。請參閱[健康檢查端點](/docs/self-hosting/configuration-reference/#health-endpoints)。請設定 `terminationGracePeriodSeconds: 180`，以同樣保留 3 分鐘的時間儲存資料。

## 選擇容器的使用者 {#choose-the-user-of-the-container}

LeapMux 以 `leapmux` 帳號執行，其 UID 為 1000，GID 為 1000。使用具名磁碟區時，您不需要進行任何設定。

當您掛載主機的目錄（例如原始碼）時，以哪個使用者執行容器就很重要，因為代理程式必須寫入屬於您的檔案。您有兩種選擇：

- **您的目錄屬於 UID 1000：**\ 直接掛載該目錄。這是大多數 Linux 機器上第一個帳號的 UID。`id -u` 會顯示您的 UID。
- **您的目錄屬於其他 UID：**\ 以 `root` 啟動容器，並將您的 ID 提供給 LeapMux。LeapMux 會先切換為這些 ID，然後才啟動：

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

採用第二種選擇時，請遵守下列規則：

- **對使用該磁碟區的每個容器使用相同的選項，**\ 執行 `create-admin` 與 `register` 時也一樣。
- **使用新的磁碟區。**\ LeapMux 會將資料與建立資料的 UID 綁定，並拒絕在其他 UID 下使用該資料。
- **在 `docker exec` 中加入 `--user leapmux`，**\ 因為 `docker exec` 在此容器中會以 `root` 執行。
- **請勿使用唯讀的根檔案系統。**\ LeapMux 會將新的 ID 寫入 `/etc/passwd` 與 `/etc/group`。
- **選擇映像檔未使用的 UID。**\ 例如，65534 屬於 `nobody`。

請勿單獨使用 `--user 1001:1001` 或其他 UID。映像檔中沒有對應的帳號，因此 LeapMux 找不到家目錄，容器也會停止。

{{< callout type="warning" >}}
如果使用 `--user root` 但未設定 `LEAPMUX_UID` 與 `LEAPMUX_GID`，LeapMux 與所有代理程式在容器中都會以 `root` 執行，並可以變更所掛載目錄中的每個檔案。如果某個代理程式確實需要這樣執行，請將磁碟區掛載在 `/root`，因為此時 LeapMux 會將檔案存放在該處。
{{< /callout >}}

## 限制容器 {#restrict-the-container}

有些平台會移除容器的權限，此時 LeapMux 需要更多選項。如果符合多列，請合併使用這些選項：

| 若使用 | 需一併設定 |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`。在 Kubernetes 中則是 `allowPrivilegeEscalation: false`。 |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` 與 `--tmpfs /tmp` |
| `--cap-drop ALL`，以及 `LEAPMUX_UID` 或 `LEAPMUX_GID` | 為 `CHOWN`、`SETUID` 與 `SETGID` 設定 `--cap-add`。Ubuntu 映像檔還需要 `DAC_READ_SEARCH`。 |
| `--cap-drop ALL`，且 LeapMux 以 `root` 執行 | `--cap-add CHOWN` |

映像檔以數字指定使用者，因此 Kubernetes 可以接受沒有 `runAsUser` 的 `runAsNonRoot: true`。

如果您自己的映像檔透過指令碼啟動 LeapMux，請勿在指令碼中使用 `#!/command/with-contenv`。這一行會將 `HOME` 重設為 `/root`，導致 LeapMux 無法寫入檔案。

## 如果發生問題 {#if-something-goes-wrong}

請先執行 `docker logs <container>`。如需訊息的說明，請參閱[解決服務與容器問題](/docs/troubleshooting/services-and-containers/)。

## 相關頁面 {#related}

- [正式環境檢查清單](/docs/self-hosting/production-checklist/)：供團隊使用的 Hub 需要符合的條件。
- [管理 Worker](/docs/self-hosting/managing-workers/)：透過指令碼註冊，以及 Worker 的檔案。
- [設定](/docs/self-hosting/configuration/)：選項、位址與資料庫。
