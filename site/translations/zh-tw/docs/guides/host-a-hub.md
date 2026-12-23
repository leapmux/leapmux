---
title: "在自己的伺服器上架設 Hub"
description: "將全新的 Linux 伺服器設定為支援 HTTPS 的 LeapMux Hub，安全地建立管理員帳號，並連接兩台執行程式開發代理程式的機器。"
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

本指南會將一台全新的 Linux 伺服器設定為支援 HTTPS 的 Hub，然後將兩台機器連接到該 Hub。Hub 是負責處理登入並傳遞訊息的伺服器。Worker 則是在每台機器上負責執行代理程式的程式。

多人使用 LeapMux，或您希望從任何裝置連線至自己的機器時，就需要 Hub。如果只使用一台電腦，或機器可以透過 SSH 連線，則[不需要 Hub](/docs/getting-started/choose-a-setup/)。

## 開始之前 {#before-you-begin}

- **一台伺服器：**\ 執行 Debian 12、Ubuntu 24.04 或更新版本。較舊的版本沒有本指南所用網頁伺服器的套件。伺服器必須有公用 IP 位址，以及可以使用 `sudo` 的帳號。
- **Hub 的名稱：**\ 例如 `hub.example.com`，其 DNS 記錄指向該伺服器。請在每個步驟中使用您自己的名稱。
- **開放連接埠 80 與 443：**\ 請在防火牆中開放這兩個連接埠。連接埠 4327 則保持關閉。
- **一台或兩台供代理程式使用的機器：**\ 執行 Linux 或 macOS，並已安裝且登入您的程式開發代理程式。

## 設定伺服器 {#set-up-the-server}

{{% steps %}}

### 為 Hub 建立帳號 {#create-an-account-for-the-hub}

Hub 以專屬的帳號執行，而不是以 `root` 執行。

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

第一個命令會要求輸入新密碼。請記住這組密碼，因為 `sudo` 稍後會要求輸入。其他問題按 `Enter` 即可。最後一個命令會將您切換為 `leapmux`。請留在此 shell 中，直到後續步驟指示您離開為止。

### 安裝 LeapMux 與 Caddy {#install-leapmux-and-caddy}

Caddy 是網頁伺服器，會在後續步驟中提供 HTTPS。

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` 會將程式安裝到 `/usr/local/bin`，讓所有帳號都能立即找到程式。如果未設定，指令碼會使用 `~/.local/bin`，而新帳號要到下次登入之後，才能找到該處的程式。

即使指令碼提示您執行 `leapmux up`，也請勿執行。該命令只會為單一電腦啟動 LeapMux，並占用 Hub 的連接埠。

### 暫時不公開 Hub {#keep-the-hub-private-for-now}

使用此檔案時，只有伺服器上的程式可以連線至 Hub。沒有此檔案時，Hub 會在所有網路上接聽連線。

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### 建立管理員 {#create-the-administrator}

{{< callout type="warning" >}}
第一個開啟新 Hub 的人會成為管理員。請先建立您的帳號，再讓 Hub 可以從外部存取。
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

將 `alice` 替換為您自己的名稱，並輸入至少 8 個字元的密碼。命令會顯示 `Created administrator "alice"` 以及資料庫的路徑。此命令不需要 `--config`，因為您的設定檔只變更接聽位址，而此命令不會使用該位址。

### 啟動 Hub {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux 會顯示即將安裝的服務。輸入 `y`。如果 `sudo` 接著要求輸入密碼，請輸入 `leapmux` 帳號的密碼。命令會顯示 `Hub started.`。從現在起，Hub 也會在伺服器開機時啟動。

### 加入 HTTPS {#add-https}

在檔案的第一行填入您的 Hub 名稱。

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy 會自動取得憑證。稍待片刻，然後開啟 `https://hub.example.com`。您會看到登入頁面。

### 移除 Hub 帳號的 `sudo` 權限 {#remove-the-sudo-right-of-the-hub-account}

現在可以從網際網路連線至 Hub，且 Hub 的帳號不再需要 `sudo`。使用 `exit` 離開 `leapmux` 的 shell，然後以您最初使用的帳號執行下列命令：

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

重新啟動會結束仍具有舊權限的所有程式。等待 1 分鐘，然後再次開啟 `https://hub.example.com`。如果頁面正常顯示，就表示 Hub 已自動啟動。

Hub 帳號無法再重新啟動服務。如果其他頁面指示您執行 `leapmux daemon hub restart`，請改為以您最初的帳號執行 `sudo reboot`。

### 設定 Hub 的位址 {#tell-the-hub-its-address}

以管理員身分登入。按一下左上角的 **Menu** 按鈕，然後選擇 **Preferences…**。接著依序變更 **Administration** 下方的 3 項設定：

1. 在 **General** 中，將 **Public base URL** 設為 `https://hub.example.com`。
2. 在 **General** 中，啟用 **Secure cookies**。LeapMux 會將您登出。請重新登入，並再次開啟 **Preferences…**。
3. 在 **Network Access** 中，找到 **Trusted reverse proxies**。按一下 **Add → IP Address or Range**，然後輸入 `127.0.0.1`。以相同方式新增 `::1`，然後按一下 **Apply**。

如果沒有看到這些頁面，請按一下 **Unlock Administration…**，然後輸入您的密碼。

{{% /steps %}}

## 連接您的機器 {#connect-your-machines}

請在每台機器上執行下列步驟。

{{% steps %}}

### 檢查帳號 {#check-the-account}

使用存放程式碼且已登入代理程式的帳號登入機器。代理程式可以執行此帳號能執行的所有操作，因此絕不可使用 `root`。安裝與啟動需要 `sudo`，但 `sudo` 必須要求輸入密碼。請執行下列命令檢查：

```bash
sudo -k
sudo -n true
```

第一個命令會讓 `sudo` 清除您先前輸入過的密碼。第二個命令會嘗試在不輸入密碼的情況下使用 `sudo`。出現錯誤訊息才是正確的結果。

如果沒有出現任何訊息，表示 `sudo` 不需要密碼，機器上的每個代理程式都能取得 `root` 身分。雲端伺服器的第一個帳號（例如 `ubuntu`）通常就是如此。請勿使用此帳號。在 Debian 與 Ubuntu 上，使用 `sudo adduser <name>` 與 `sudo usermod -aG sudo <name>` 建立另一個帳號，並使用 `sudo -iu <name>` 切換到該帳號。如果該帳號沒有您的代理程式，請先安裝。接著登入代理程式，並複製（clone）您的儲存庫。

### 在機器上安裝 LeapMux {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

此命令與在伺服器上使用的命令相同。如果該帳號已在使用 `~/.local/bin`，也可以使用較短的形式 `curl -fsSL https://leapmux.dev/install.sh | sh`。

在此處也請勿執行 `leapmux up`。

### 註冊機器 {#register-the-machine}

在 LeapMux 中，按一下左側邊欄 **Workers** 區段中的 **+**。輸入 **Worker name**，例如 `build-1`。從對話方塊複製第一個命令，並在該機器上執行。命令類似下列內容：

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

命令會顯示 `Worker registered.`。如果發生錯誤，請參閱[註冊失敗時](/docs/machines/outbound-worker/#when-registration-fails)。

### 啟動 Worker {#start-the-worker}

在該機器上執行對話方塊中的第二個命令：

```bash
leapmux daemon worker start
```

命令會詢問 LeapMux 的啟動時機。輸入 `2`，讓 Worker 在無人登入時也能執行。然後輸入 `y`，並在 `sudo` 要求時輸入您的密碼。對話方塊現在會顯示該機器已上線。關閉對話方塊，並為下一台機器重新開啟，因為每個金鑰只能使用一次。

{{% /steps %}}

## 檢查結果 {#check-the-result}

在您自己的電腦上，[安裝 `leapmux` 命令](/docs/getting-started/installation/)，然後執行：

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

第一個命令會開啟瀏覽器以確認登入。第二個命令會透過 Hub 將加密訊息傳送至該機器並傳回，然後顯示 `latency_ms`。現在您可以在該機器上[啟動代理程式](/docs/agents/start-an-agent/)。

## 如果發生問題 {#if-something-goes-wrong}

- **瀏覽器沒有顯示頁面，或顯示憑證錯誤：**\ 檢查 DNS 記錄是否指向該伺服器，以及連接埠 80 與 443 是否已開放。`sudo journalctl -u caddy -n 50` 會顯示 Caddy 未取得憑證的原因。
- **頁面顯示「Create the first administrator account」（建立第一個管理員帳號）：**\ 此 Hub 沒有管理員。請立即建立帳號，以免被其他人搶先。
- **Hub 無法啟動：**\ 在伺服器上，使用 `sudo -iu leapmux` 切換到 Hub 的帳號。執行 `leapmux daemon hub status`，並在[解決服務與容器問題](/docs/troubleshooting/services-and-containers/)中查詢所顯示的訊息。
- **Worker 無法啟動，或機器一直處於離線狀態：**\ 在該機器上執行 `leapmux daemon worker status`，並參閱[解決機器與網路問題](/docs/troubleshooting/workers-and-network/)。

## 後續步驟 {#next-steps}

- [正式環境檢查清單](/docs/self-hosting/production-checklist/)：在其他人使用 Hub 之前需要加入的項目。
- [升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)：建立您的第一份備份。
- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：為團隊建立帳號。
